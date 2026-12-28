//go:build darwin || linux

package sys

import (
	"encoding/json"
	"os"

	"golang.org/x/sys/unix"
)

// TerminalSettings encodes the terminal's modes for SetTerminalSettings in
// the process that this one becomes.
func TerminalSettings(terminal *os.File) (string, error) {
	var encoded []byte
	err := controlFile(terminal, func(fd int) error {
		settings, err := unix.IoctlGetTermios(fd, terminalRequest)
		if err != nil {
			return err
		}
		encoded, err = json.Marshal(settings)
		return err
	})
	return string(encoded), err
}

// SetTerminalSettings keeps what was typed and not read.
func SetTerminalSettings(terminal *os.File, encoded string) error {
	var settings unix.Termios
	if err := json.Unmarshal([]byte(encoded), &settings); err != nil {
		return err
	}
	return controlFile(terminal, func(fd int) error { return unix.IoctlSetTermios(fd, setPTYSettingsRequest, &settings) })
}

// TakesLines reports whether the terminal still edits and hands over whole
// lines. A program that reads each key has turned that off. Unknown is false.
func TakesLines(terminal *os.File) bool {
	lines := false
	err := controlFile(terminal, func(fd int) error {
		settings, err := unix.IoctlGetTermios(fd, terminalRequest)
		if err == nil {
			lines = settings.Lflag&unix.ICANON != 0
		}
		return err
	})
	return err == nil && lines
}

// DropTerminalInput discards what was typed and not read.
func DropTerminalInput(terminal *os.File) error {
	return controlFile(terminal, dropInput)
}
