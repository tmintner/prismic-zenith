//go:build !windows

package collector

import (
	"io/fs"
	"syscall"
)

// allocatedBytes is the space a file actually uses on disk (512-byte blocks),
// so sparse files and cloud placeholders are not overcounted.
func allocatedBytes(info fs.FileInfo) int64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return int64(st.Blocks) * 512
	}
	return info.Size()
}

// deviceOf returns the device a file lives on, to avoid crossing mount points.
func deviceOf(info fs.FileInfo) (uint64, bool) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Dev), true
	}
	return 0, false
}
