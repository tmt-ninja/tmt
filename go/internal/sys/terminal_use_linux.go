package sys

import (
	"strconv"

	"golang.org/x/sys/unix"
)

func terminalPath(device uint64) string {
	const firstMajor, minors = 136, 1 << 20
	major, minor := (device>>8)&0xfff, device&0xff|(device>>12)&0xfff00
	if major < firstMajor || major > firstMajor+7 {
		return ""
	}
	path := "/dev/pts/" + strconv.FormatUint((major-firstMajor)*minors+minor, 10)
	var stat unix.Stat_t
	if unix.Lstat(path, &stat) != nil || uint64(unix.Major(uint64(stat.Rdev))) != major || uint64(unix.Minor(uint64(stat.Rdev))) != minor {
		return ""
	}
	return path
}
