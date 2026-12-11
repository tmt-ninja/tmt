//go:build darwin || linux

package sys

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// PTYSlave is the saved identity and terminal settings of one live master's
// slave. Keeping the master open retains the terminal across child lifetimes.
type PTYSlave struct {
	path     string
	info     os.FileInfo
	settings unix.Termios
}

func SavePTYSlave(slave *os.File) (PTYSlave, error) {
	info, err := slave.Stat()
	if err != nil {
		return PTYSlave{}, err
	}
	if info.Mode()&os.ModeCharDevice == 0 {
		return PTYSlave{}, os.ErrInvalid
	}
	var attributes *unix.Termios
	err = controlFile(slave, func(fd int) error {
		var err error
		attributes, err = unix.IoctlGetTermios(fd, terminalRequest)
		return err
	})
	if err != nil {
		return PTYSlave{}, err
	}
	return PTYSlave{path: slave.Name(), info: info, settings: *attributes}, nil
}

// Open reopens that exact slave without taking the caller's controlling
// terminal and restores the settings saved before the first child ran.
func (s PTYSlave) Open() (*os.File, error) {
	if s.info == nil {
		return nil, os.ErrInvalid
	}
	fd, err := unix.Open(s.path, unix.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	slave := os.NewFile(uintptr(fd), s.path)
	info, err := slave.Stat()
	if err != nil {
		return nil, errors.Join(err, slave.Close())
	}
	if !os.SameFile(info, s.info) {
		return nil, errors.Join(os.ErrInvalid, slave.Close())
	}
	if err := unix.IoctlSetTermios(fd, setPTYSettingsRequest, &s.settings); err != nil {
		return nil, errors.Join(err, slave.Close())
	}
	return slave, nil
}
