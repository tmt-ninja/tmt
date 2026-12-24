package sys

import "golang.org/x/sys/unix"

const terminalRequest = unix.TIOCGETA

func dropInput(fd int) error { return unix.IoctlSetPointerInt(fd, unix.TIOCFLUSH, unix.TCIFLUSH) }
