package sys

import "golang.org/x/sys/unix"

const terminalRequest = unix.TCGETS

func dropInput(fd int) error { return unix.IoctlSetInt(fd, unix.TCFLSH, unix.TCIFLUSH) }
