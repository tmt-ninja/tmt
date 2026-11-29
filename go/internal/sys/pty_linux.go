package sys

import (
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

const setPTYSettingsRequest = unix.TCSETS

func openPTYSlave(master int) (int, string, error) {
	if err := unix.IoctlSetPointerInt(master, unix.TIOCSPTLCK, 0); err != nil {
		return -1, "", err
	}
	number, err := unix.IoctlGetInt(master, unix.TIOCGPTN)
	if err != nil {
		return -1, "", err
	}
	name := "/dev/pts/" + strconv.Itoa(number)
	fd, err := unix.Open(name, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	return fd, name, err
}

func ptyWaitContinued(status syscall.WaitStatus) bool { return status.Continued() }
