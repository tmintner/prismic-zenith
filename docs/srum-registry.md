# SRUM data in the registry: why Stethos has a probe, not a decoder

Windows writes SRUM (System Resource Usage Monitor) usage to
`C:\Windows\System32\sru\SRUDB.dat` about once an hour. We looked into reading
the not-yet-flushed data from the registry so Stethos could show the last hour
too. This note records what we found and why Stethos only *probes* the registry.

## What the sources say

| Claim | Status | Source |
|---|---|---|
| Windows 8 / early Windows 10 cached SRUM records under `HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\SRUM\Extensions\{GUID}\RecordSets` before flushing them to SRUDB.dat | Confirmed by several sources | Khatri 2015; FRSecure 2020; Velociraptor 2019 |
| A `RecordSetCount` DWORD gives the number of record sets | Reported (Khatri 2015, via a search summary; the paper itself could not be fetched) | Khatri 2015 |
| On Windows 10 and Server 2019 (build 17763) the SRUM key exists but there are **no RecordSets** with temporary data | Confirmed by direct observation | 1234n6 2019 |
| Recent Windows no longer stages SRUM records in the registry; pending data is kept in an in-memory "Tier1" store (updated every 60 s) and flushed to SRUDB.dat ("Tier2") about hourly | Stated, no test environment named | Chainsaw wiki (2023 SANS DFIR summit research) |
| Layout of the cached record values (offsets, fields, mapping to SRUDB.dat tables) | **Not documented anywhere we found** | Velociraptor: its artifacts "are not able to parse the registry cache" |
| `Extensions\{GUID}` keys hold each SRUM provider's registration (DLL name), not usage | Confirmed | winreg-kb `srum_extensions` |

No Windows 11 test was found in any source, so "Windows 11 keeps pending data in
memory" is inferred from the Chainsaw statement, not observed.

## What Stethos does

- **No registry decoder.** There is no public format to decode, and on current
  Windows there is very likely nothing to decode. Writing `source="srum_registry"`
  metrics from a guessed layout would risk wrong numbers and double counting.
- **A probe** (`pkg/collector/srum_probe_windows.go`) runs every `collect_interval`.
  It walks `SRUM\Extensions\{GUID}\RecordSets` (and up to four levels of subkeys)
  and logs each value's key, name, type and size. It writes no metrics and logs
  only when the result changes. On a machine where RecordSets exist, that log is
  the starting point for working out the format.
- **SRUDB.dat is read every `collect_interval`** instead of hourly. The read is
  incremental (`stethos_srum_state.json`) and skips the VSS copy when the live
  file's modification time hasn't changed, with a full read at least hourly.
  New rows still only appear when Windows flushes, but Stethos picks a flush up
  within one interval instead of up to an hour later.

## Sources

- Y. Khatri, "Forensic implications of System Resource Usage Monitor (SRUM) data in Windows 8", Digital Investigation, 2015 — https://www.sciencedirect.com/science/article/abs/pii/S1742287615000031
- Chainsaw wiki, SRUM Analysis — https://github.com/WithSecureOpenSource/chainsaw/wiki/SRUM-Analysis
- 1234n6, "Some testing of SRUM on Windows Server 2019" — https://blog.1234n6.com/2019/01/some-testing-of-srum-on-windows-server.html
- Velociraptor, "Digging into the System Resource Usage Monitor (SRUM)" — https://www.velociraptor-docs.org/blog/2019/2019-12-31_digging-into-the-system-resource-usage-monitor-srum-afbadb1a375/
- FRSecure, "Windows Forensics: Evidence of Execution" — https://frsecure.com/blog/windows-forensics-execution/
- winreg-kb, `srum_extensions` — https://winreg-kb.readthedocs.io/en/latest/_modules/winregrc/scripts/srum_extensions.html
- SANS ISC, SRUM-DUMP v3 — https://isc.sans.edu/diary/31896
