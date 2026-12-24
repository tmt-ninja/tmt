package sys

import (
	"fmt"

	"golang.org/x/sys/unix"
)

func terminalPath(device uint64) string {
	path := fmt.Sprintf("/dev/ttys%03d", unix.Minor(device))
	var stat unix.Stat_t
	if unix.Lstat(path, &stat) != nil || uint64(uint32(stat.Rdev)) != device {
		return ""
	}
	return path
}
