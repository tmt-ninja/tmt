//go:build darwin || linux

package sys

import (
	"os"
	"strconv"
	"syscall"
)

// fallbackDescriptorScan bounds the probe used only when the descriptor
// directory cannot be listed.
const fallbackDescriptorScan = 1 << 16

// CloseInheritedOnExec marks every descriptor above stderr close-on-exec.
// The process keeps using them; only processes it starts later lose them.
func CloseInheritedOnExec() {
	if names, err := descriptorNames(); err == nil {
		for _, name := range names {
			if fd, err := strconv.Atoi(name); err == nil && fd > 2 {
				syscall.CloseOnExec(fd)
			}
		}
		return
	}
	limit := fallbackDescriptorScan
	var rlimit syscall.Rlimit
	if syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rlimit) == nil && rlimit.Cur < uint64(limit) {
		limit = int(rlimit.Cur)
	}
	for fd := 3; fd < limit; fd++ {
		syscall.CloseOnExec(fd)
	}
}

// descriptorNames lists open descriptors. The listing's own descriptor is
// already close-on-exec, so marking it again is harmless.
func descriptorNames() ([]string, error) {
	dir, err := os.Open("/dev/fd")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	return dir.Readdirnames(-1)
}
