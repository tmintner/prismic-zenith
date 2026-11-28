//go:build windows

package collector

import "io/fs"

// allocatedBytes returns the file size; Windows doesn't expose allocated size
// through os.FileInfo.
func allocatedBytes(info fs.FileInfo) int64 { return info.Size() }

// deviceOf is not available from os.FileInfo on Windows; mount points inside
// the scanned tree are rare there, and junctions are skipped as links.
func deviceOf(fs.FileInfo) (uint64, bool) { return 0, false }
