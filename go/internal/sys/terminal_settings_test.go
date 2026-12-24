//go:build darwin || linux

package sys

import (
	"encoding/json"
	"testing"

	"golang.org/x/sys/unix"
)

func TestTerminalSettingsComeBackAndInputCanBeDropped(t *testing.T) {
	master, slave, err := OpenPTY(80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer slave.Close()
	first, err := TerminalSettings(slave)
	if err != nil {
		t.Fatal(err)
	}
	if err := controlFile(slave, func(fd int) error {
		raw, err := unix.IoctlGetTermios(fd, terminalRequest)
		if err != nil {
			return err
		}
		raw.Lflag &^= unix.ICANON | unix.ECHO | unix.ISIG
		return unix.IoctlSetTermios(fd, setPTYSettingsRequest, raw)
	}); err != nil {
		t.Fatal(err)
	}
	if now, err := TerminalSettings(slave); err != nil || now == first {
		t.Fatalf("not raw: %v", err)
	}
	if _, err := master.WriteString("typed\r"); err != nil {
		t.Fatal(err)
	}
	if err := DropTerminalInput(slave); err != nil {
		t.Fatal(err)
	}
	if left, err := TerminalInputWithin(slave, 0); err != nil || left {
		t.Fatalf("input is left: %v, %v", left, err)
	}
	if err := SetTerminalSettings(slave, first); err != nil {
		t.Fatal(err)
	}
	now, err := TerminalSettings(slave)
	if err != nil {
		t.Fatal(err)
	}
	// macOS notes in the modes that waiting input is to be read again.
	modes := func(encoded string) (settings unix.Termios) {
		if err := json.Unmarshal([]byte(encoded), &settings); err != nil {
			t.Fatal(err)
		}
		settings.Lflag &^= unix.PENDIN
		return settings
	}
	if modes(now) != modes(first) {
		t.Fatalf("restored %s, want %s", now, first)
	}
}
