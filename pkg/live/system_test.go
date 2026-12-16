package live

import (
	"testing"

	"github.com/shirou/gopsutil/v4/disk"
)

func TestIncludeVolume(t *testing.T) {
	cases := []struct {
		mount, fstype string
		want          bool
	}{
		{"/", "apfs", true},
		{"/System/Volumes/Data", "apfs", true},
		{"/System/Volumes/VM", "apfs", false},
		{"/System/Volumes/Preboot", "apfs", false},
		{"/dev", "devfs", false},
		{"/Volumes/External", "exfat", true},
		{`C:\`, "NTFS", true},
	}
	for _, c := range cases {
		if got := IncludeVolume(disk.PartitionStat{Mountpoint: c.mount, Fstype: c.fstype}); got != c.want {
			t.Errorf("IncludeVolume(%s, %s) = %v, want %v", c.mount, c.fstype, got, c.want)
		}
	}
}
