//go:build windows

package collector

import (
	"errors"
	"fmt"
	"strings"
	"sync"

	"golang.org/x/sys/windows/registry"
)

const srumExtensionsKey = `SOFTWARE\Microsoft\Windows NT\CurrentVersion\SRUM\Extensions`

// srumProbeMaxDepth limits how deep the probe walks below each RecordSets key.
const srumProbeMaxDepth = 4

var (
	srumProbeMu   sync.Mutex
	srumProbeLast string
)

// ProbeSrumRegistry looks for SRUM records staged in the registry under
// SRUM\Extensions\{GUID}\RecordSets and logs the value names, types and
// sizes it finds. It writes no metrics: the layout of these values is not
// publicly documented (see srum_probe.go). The report is printed only when
// it differs from the previous run's.
func ProbeSrumRegistry() error {
	lines, err := probeSrumRegistry()
	if err != nil {
		return err
	}
	sig := srumProbeSignature(lines)
	srumProbeMu.Lock()
	changed := sig != srumProbeLast
	srumProbeLast = sig
	srumProbeMu.Unlock()
	if changed {
		for _, l := range lines {
			fmt.Println(l)
		}
	}
	return nil
}

func probeSrumRegistry() ([]string, error) {
	ext, err := registry.OpenKey(registry.LOCAL_MACHINE, srumExtensionsKey, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE)
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return []string{"srum registry probe: SRUM\\Extensions key not found"}, nil
		}
		return nil, fmt.Errorf("open %s: %w", srumExtensionsKey, err)
	}
	defer ext.Close()

	guids, err := ext.ReadSubKeyNames(-1)
	if err != nil {
		return nil, fmt.Errorf("list SRUM extensions: %w", err)
	}

	var values []srumRegistryValue
	recordSetKeys := 0
	for _, guid := range guids {
		path := guid + `\RecordSets`
		k, err := registry.OpenKey(ext, path, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE)
		if err != nil {
			continue // most extensions have no RecordSets key
		}
		recordSetKeys += walkSrumRecordSets(k, path, 0, &values)
		k.Close()
	}
	return srumProbeReport(len(guids), recordSetKeys, values), nil
}

// walkSrumRecordSets collects the values of key and its subkeys and returns
// how many keys it visited. It reads only each value's type and size.
func walkSrumRecordSets(k registry.Key, path string, depth int, out *[]srumRegistryValue) int {
	visited := 1
	if names, err := k.ReadValueNames(-1); err == nil {
		for _, name := range names {
			n, typ, err := k.GetValue(name, nil)
			if err != nil && !errors.Is(err, registry.ErrShortBuffer) {
				continue
			}
			*out = append(*out, srumRegistryValue{Key: path, Name: name, Type: typ, Size: n})
		}
	}
	if depth >= srumProbeMaxDepth {
		return visited
	}
	subs, err := k.ReadSubKeyNames(-1)
	if err != nil {
		return visited
	}
	for _, sub := range subs {
		sk, err := registry.OpenKey(k, sub, registry.ENUMERATE_SUB_KEYS|registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		visited += walkSrumRecordSets(sk, strings.Join([]string{path, sub}, `\`), depth+1, out)
		sk.Close()
	}
	return visited
}
