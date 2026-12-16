//go:build windows

package live

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"sort"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	modwevtapi                   = windows.NewLazySystemDLL("wevtapi.dll")
	procEvtQuery                 = modwevtapi.NewProc("EvtQuery")
	procEvtClose                 = modwevtapi.NewProc("EvtClose")
	procEvtNext                  = modwevtapi.NewProc("EvtNext")
	procEvtRender                = modwevtapi.NewProc("EvtRender")
	procEvtOpenPublisherMetadata = modwevtapi.NewProc("EvtOpenPublisherMetadata")
	procEvtFormatMessage         = modwevtapi.NewProc("EvtFormatMessage")
)

const (
	evtQueryChannelPath      = 0x1
	evtQueryReverseDirection = 0x200
	evtRenderEventXml        = 1
	evtFormatMessageEvent    = 1
)

func evtQuery(path, query string) (windows.Handle, error) {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	q, err := syscall.UTF16PtrFromString(query)
	if err != nil {
		return 0, err
	}
	r, _, e := procEvtQuery.Call(0, uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(q)), evtQueryChannelPath|evtQueryReverseDirection)
	if r == 0 {
		return 0, e
	}
	return windows.Handle(r), nil
}

func evtClose(h windows.Handle) {
	if h != 0 {
		procEvtClose.Call(uintptr(h))
	}
}

// evtNext returns the next batch of event handles; an empty batch means done.
func evtNext(rs windows.Handle, buf []windows.Handle) ([]windows.Handle, error) {
	var returned uint32
	r, _, e := procEvtNext.Call(uintptr(rs), uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])), 2000, 0, uintptr(unsafe.Pointer(&returned)))
	if r == 0 {
		if errors.Is(e, windows.ERROR_NO_MORE_ITEMS) {
			return nil, nil
		}
		return nil, e
	}
	return buf[:returned], nil
}

func renderEventXML(ev windows.Handle) (string, error) {
	var used, props uint32
	r, _, e := procEvtRender.Call(0, uintptr(ev), evtRenderEventXml, 0, 0, uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&props)))
	if r == 0 && !errors.Is(e, windows.ERROR_INSUFFICIENT_BUFFER) {
		return "", e
	}
	buf := make([]uint16, used/2+1)
	r, _, e = procEvtRender.Call(0, uintptr(ev), evtRenderEventXml, uintptr(len(buf)*2), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&props)))
	if r == 0 {
		return "", e
	}
	return syscall.UTF16ToString(buf), nil
}

// publishers caches publisher metadata handles for message formatting.
type publishers map[string]windows.Handle

func (p publishers) get(name string) windows.Handle {
	if h, ok := p[name]; ok {
		return h
	}
	var h windows.Handle
	if n, err := syscall.UTF16PtrFromString(name); err == nil {
		r, _, _ := procEvtOpenPublisherMetadata.Call(0, uintptr(unsafe.Pointer(n)), 0, 0, 0)
		h = windows.Handle(r)
	}
	p[name] = h // 0 when the provider has no metadata: don't retry
	return h
}

func (p publishers) close() {
	for _, h := range p {
		evtClose(h)
	}
}

// formatMessage renders the event's message text from its provider's
// message table; "" if that fails.
func formatMessage(pub, ev windows.Handle) string {
	if pub == 0 {
		return ""
	}
	var used uint32
	r, _, e := procEvtFormatMessage.Call(uintptr(pub), uintptr(ev), 0, 0, 0, evtFormatMessageEvent, 0, 0, uintptr(unsafe.Pointer(&used)))
	if r == 0 && !errors.Is(e, windows.ERROR_INSUFFICIENT_BUFFER) || used == 0 {
		return ""
	}
	buf := make([]uint16, used)
	r, _, _ = procEvtFormatMessage.Call(uintptr(pub), uintptr(ev), 0, 0, 0, evtFormatMessageEvent, uintptr(used), uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&used)))
	if r == 0 {
		return ""
	}
	return strings.TrimSpace(syscall.UTF16ToString(buf))
}

type winEventXML struct {
	System struct {
		Provider struct {
			Name string `xml:"Name,attr"`
		} `xml:"Provider"`
		EventID     int    `xml:"EventID"`
		Level       int    `xml:"Level"`
		Channel     string `xml:"Channel"`
		TimeCreated struct {
			SystemTime string `xml:"SystemTime,attr"`
		} `xml:"TimeCreated"`
		Execution struct {
			ProcessID int `xml:"ProcessID,attr"`
		} `xml:"Execution"`
	} `xml:"System"`
	EventData struct {
		Data []struct {
			Name  string `xml:"Name,attr"`
			Value string `xml:",chardata"`
		} `xml:"Data"`
	} `xml:"EventData"`
}

var winLevels = map[int]string{0: "info", 1: "critical", 2: "error", 3: "warning", 4: "info", 5: "debug"}

// buildXPath turns the query into an Event Log XPath filter.
func buildXPath(q LogQuery) (string, error) {
	const layout = "2006-01-02T15:04:05.000Z"
	conds := []string{fmt.Sprintf("TimeCreated[@SystemTime>='%s' and @SystemTime<='%s']",
		q.Start.UTC().Format(layout), q.End.UTC().Format(layout))}
	switch q.Level {
	case "error":
		conds = append(conds, "(Level=1 or Level=2)")
	case "fault":
		conds = append(conds, "Level=1")
	case "warning":
		conds = append(conds, "Level=3")
	case "info", "default":
		conds = append(conds, "(Level=0 or Level=4)")
	case "debug":
		conds = append(conds, "Level=5")
	}
	if q.Process != "" {
		if strings.ContainsAny(q.Process, `'"<>&`) {
			return "", fmt.Errorf("process must not contain quotes or <>&")
		}
		conds = append(conds, fmt.Sprintf("Provider[@Name='%s']", q.Process))
	}
	return "*[System[" + strings.Join(conds, " and ") + "]]", nil
}

// QueryLogs reads the Windows Event Log, which keeps its own history (each
// channel is capped by size), so nothing is stored.
func QueryLogs(ctx context.Context, q LogQuery) (*LogResult, error) {
	if err := q.Validate(time.Now()); err != nil {
		return nil, err
	}
	if q.Predicate != "" {
		return nil, fmt.Errorf("predicate is macOS only; on Windows use level, process (event provider), subsystem (channel) and contains")
	}
	xpath, err := buildXPath(q)
	if err != nil {
		return nil, err
	}
	channels := q.Channels
	if q.Subsystem != "" {
		channels = []string{q.Subsystem}
	}
	if len(channels) == 0 {
		channels = []string{"System", "Application"}
	}
	ctx, cancel := context.WithTimeout(ctx, q.Timeout)
	defer cancel()

	res := &LogResult{
		Source: "Windows Event Log (" + strings.Join(channels, ", ") + ")",
		Start:  q.Start.Format(time.RFC3339),
		End:    q.End.Format(time.RFC3339),
		Filter: xpath,
	}
	if q.Contains != "" {
		res.Filter += fmt.Sprintf(" + message contains %q", q.Contains)
	}
	c := newCollector(&q)
	var entries []LogEntry
	pubs := publishers{}
	defer pubs.close()
	contains := strings.ToLower(q.Contains)
	var errs []string

	for _, ch := range channels {
		n, err := readChannel(ctx, ch, xpath, pubs, func(e LogEntry) bool {
			if contains != "" && !strings.Contains(strings.ToLower(e.Message), contains) {
				return true
			}
			if q.StatsBy != "" {
				c.add(e)
				return true
			}
			entries = append(entries, e)
			return len(entries) < q.Limit*len(channels) // newest first: enough per channel
		})
		_ = n
		if err != nil {
			errs = append(errs, ch+": "+err.Error())
		}
		if ctx.Err() != nil {
			res.Truncated = true
			res.Note = fmt.Sprintf("stopped after %s; narrow the time window or add filters", q.Timeout)
			break
		}
	}
	if len(errs) == len(channels) {
		return nil, fmt.Errorf("event log query failed: %s", strings.Join(errs, "; "))
	}
	if len(errs) > 0 {
		res.Note = strings.TrimSpace(res.Note + " Some channels failed: " + strings.Join(errs, "; "))
	}
	if q.StatsBy != "" {
		res.Matched = c.matched
		res.Stats = c.stats()
		return res, nil
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Time > entries[j].Time })
	res.Matched = len(entries)
	if len(entries) > q.Limit {
		entries = entries[:q.Limit]
		res.Truncated = true
	}
	res.Entries = entries
	return res, nil
}

// readChannel reads matching events newest first, calling add until it
// returns false.
func readChannel(ctx context.Context, channel, xpath string, pubs publishers, add func(LogEntry) bool) (int, error) {
	rs, err := evtQuery(channel, xpath)
	if err != nil {
		return 0, err
	}
	defer evtClose(rs)
	buf := make([]windows.Handle, 64)
	n := 0
	for ctx.Err() == nil {
		batch, err := evtNext(rs, buf)
		if err != nil {
			return n, err
		}
		if len(batch) == 0 {
			return n, nil
		}
		more := true
		for _, ev := range batch {
			if more {
				if e, ok := readEvent(ev, channel, pubs); ok {
					n++
					more = add(e)
				}
			}
			evtClose(ev)
		}
		if !more {
			return n, nil
		}
	}
	return n, ctx.Err()
}

func readEvent(ev windows.Handle, channel string, pubs publishers) (LogEntry, bool) {
	raw, err := renderEventXML(ev)
	if err != nil {
		return LogEntry{}, false
	}
	var x winEventXML
	if err := xml.Unmarshal([]byte(raw), &x); err != nil {
		return LogEntry{}, false
	}
	provider := x.System.Provider.Name
	msg := formatMessage(pubs.get(provider), ev)
	if msg == "" {
		// No message table: fall back to the event's data values.
		var vals []string
		for _, d := range x.EventData.Data {
			if v := strings.TrimSpace(d.Value); v != "" {
				if d.Name != "" {
					v = d.Name + "=" + v
				}
				vals = append(vals, v)
			}
		}
		msg = fmt.Sprintf("EventID %d from %s", x.System.EventID, provider)
		if len(vals) > 0 {
			msg += ": " + strings.Join(vals, "; ")
		}
	}
	ts := x.System.TimeCreated.SystemTime
	if t, err := time.Parse(time.RFC3339Nano, ts); err == nil {
		ts = t.Local().Format("2006-01-02T15:04:05.000Z07:00")
	}
	sub := x.System.Channel
	if sub == "" {
		sub = channel
	}
	return LogEntry{
		Time:      ts,
		Process:   provider,
		PID:       x.System.Execution.ProcessID,
		Subsystem: sub,
		Level:     winLevels[x.System.Level],
		EventID:   x.System.EventID,
		Message:   msg,
	}, true
}
