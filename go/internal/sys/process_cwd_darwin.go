package sys

import (
	"bytes"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

// These are the 64-bit Darwin proc_vnodepathinfo ABI from sys/proc_info.h.
// The kernel returns two vnode paths. Only pvi_cdir.vip_path is needed.
const (
	procInfoCallPIDInfo  = 2
	procPIDVnodePathInfo = 9
	vnodePathInfoSize    = 2352
	vnodeCwdOffset       = 152
	vnodePathSize        = 1024
)

func readProcessCwd(pid int) (string, bool) {
	var result [vnodePathInfoSize]byte
	size, _, err := unix.Syscall6(unix.SYS_PROC_INFO, procInfoCallPIDInfo, uintptr(pid),
		procPIDVnodePathInfo, 0, uintptr(unsafe.Pointer(&result[0])), uintptr(len(result)))
	runtime.KeepAlive(&result)
	if err != 0 {
		return "", false
	}
	return decodeVnodeCwd(&result, size)
}

func decodeVnodeCwd(result *[vnodePathInfoSize]byte, size uintptr) (string, bool) {
	if size != uintptr(len(result)) {
		return "", false
	}
	path := result[vnodeCwdOffset : vnodeCwdOffset+vnodePathSize]
	end := bytes.IndexByte(path, 0)
	if end < 0 {
		return "", false
	}
	return admitProcessCwd(string(path[:end]))
}
