package sys

import (
	"bytes"
	"runtime"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ProcessName reads the kernel's display name for one process. Treat the name
// as untrusted display text and never as process identity.
func ProcessName(pid int) string {
	if pid <= 0 {
		return ""
	}
	// Darwin sys/proc_info.h: PROC_PIDTBSDINFO returns proc_bsdinfo,
	// with pbi_comm at offset 48 and pbi_name at offset 64.
	const procPIDTBSDInfo = 3
	var result [136]byte
	size, _, err := unix.Syscall6(unix.SYS_PROC_INFO, procInfoCallPIDInfo, uintptr(pid),
		procPIDTBSDInfo, 0, uintptr(unsafe.Pointer(&result[0])), uintptr(len(result)))
	runtime.KeepAlive(&result)
	if err != 0 || size != uintptr(len(result)) {
		return ""
	}
	name, _, _ := bytes.Cut(result[64:96], []byte{0})
	if len(name) == 0 {
		name, _, _ = bytes.Cut(result[48:64], []byte{0})
	}
	return string(name)
}

// ProcessExecutable returns the exact kernel image path for one process.
func ProcessExecutable(pid int) string {
	if pid <= 0 {
		return ""
	}
	// Darwin PROC_PIDPATHINFO_MAXSIZE and PROC_PIDPATHINFO.
	const procPIDPathInfo = 11
	var path [4096]byte
	_, _, err := unix.Syscall6(unix.SYS_PROC_INFO, procInfoCallPIDInfo, uintptr(pid),
		procPIDPathInfo, 0, uintptr(unsafe.Pointer(&path[0])), uintptr(len(path)))
	runtime.KeepAlive(&path)
	if err != 0 {
		return ""
	}
	name, _, terminated := bytes.Cut(path[:], []byte{0})
	if !terminated || len(name) == 0 || name[0] != '/' || !utf8.Valid(name) {
		return ""
	}
	return string(name)
}
