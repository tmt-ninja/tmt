//go:build darwin || linux

package sys

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestPTYSlaveReopensWithOriginalTerminalSettings(t *testing.T) {
	master, slave, err := OpenPTY(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	saved, err := SavePTYSlave(slave)
	if err != nil {
		t.Fatal(err)
	}
	changed := saved.settings
	changed.Lflag ^= unix.ECHO
	err = controlFile(slave, func(fd int) error { return unix.IoctlSetTermios(fd, setPTYSettingsRequest, &changed) })
	if err != nil {
		t.Fatal(err)
	}
	if err := slave.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := saved.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	actual, err := SavePTYSlave(reopened)
	if err != nil || actual.settings != saved.settings {
		t.Fatalf("terminal settings after reopen: %+v, %v", actual.settings, err)
	}
}
