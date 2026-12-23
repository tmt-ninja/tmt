//go:build darwin || linux

package pty

import (
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

const initialScreenLimit = 1024 * 1024

// resetInputModes undoes the input modes a program may have asked for.
// Kitty's and xterm's extended keys would otherwise stay with the shell.
const resetInputModes = "\x1b[?2004l\x1b[?1004l\x1b[?1000l\x1b[?1002l\x1b[?1003l\x1b[?1005l\x1b[?1006l\x1b[?1015l\x1b[?1l\x1b>\x1b[=0;1u\x1b[>4m"

// enterScreen moves what the outer terminal shows into its own history, one
// line feed per row from the last row, before anything is painted over it.
func enterScreen(rows uint16) []byte {
	return fmt.Appendf(nil, "\x1b[r\x1b[%d;1H%s\x1b[H", rows, strings.Repeat("\n", int(rows)))
}

// clearRows blanks the outer screen a row at a time. Terminals may move a
// screen that is erased whole into history, and every repaint would then
// leave a copy there.
func clearRows(rows uint16) []byte {
	out := []byte("\x1b[0m\x1b[r\x1b[?6l")
	for row := range rows {
		out = fmt.Appendf(out, "\x1b[%d;1H\x1b[2K", row+1)
	}
	return append(out, "\x1b[H"...)
}

type attachPaint uint8

const (
	paintWaiting attachPaint = iota
	paintSnapshot
	paintDiscard
	paintLive
)

type attachScreen struct {
	paint                             attachPaint
	snapshotBytes                     int
	local                             ptyprotocol.Size
	away, retried, outstanding, again bool
	// stale: the outer normal screen is not the member's, which was drawn or
	// resized while the member was on its alternate screen.
	stale    bool
	switches screenSwitches
}

func (s *attachScreen) repaint(send func(ptyprotocol.ClientMessage) error) error {
	if s.outstanding {
		s.again = true
		return nil
	}
	s.outstanding = true
	return send(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientSnapshot})
}

func (s *attachScreen) frame(frame ptyprotocol.ServerMessage, output io.Writer, send func(ptyprotocol.ClientMessage) error) error {
	switch frame.Tag {
	case ptyprotocol.ServerSnapshotStart:
		s.paint, s.snapshotBytes = paintSnapshot, 0
		s.switches.held = nil
		if s.switches.alternate {
			// The snapshot says again whether the member is on it.
			s.switches.alternate = false
			if err := fullWrite(output, []byte("\x1b[?1049l")); err != nil {
				return err
			}
		}
		return fullWrite(output, clearRows(s.local.Rows))
	case ptyprotocol.ServerSnapshotData:
		switch s.paint {
		case paintDiscard:
			return nil
		case paintSnapshot:
			s.snapshotBytes += len(frame.Data)
			if s.snapshotBytes > initialScreenLimit {
				s.paint = paintDiscard
				s.switches.held = nil
				return fullWrite(output, clearRows(s.local.Rows))
			}
			return fullWrite(output, s.switches.filter(frame.Data))
		}
		return errTerminalProtocol
	case ptyprotocol.ServerSnapshotEnd:
		if s.paint != paintSnapshot && s.paint != paintDiscard {
			return errTerminalProtocol
		}
		if err := fullWrite(output, s.switches.held); err != nil {
			return err
		}
		s.switches.held = nil
		s.paint, s.outstanding, s.away = paintLive, false, frame.Size != s.local
		s.stale, s.switches.left, s.switches.reset = s.switches.alternate, false, false
		if s.away && !s.retried {
			s.retried, s.again, s.away = true, false, false
			if err := send(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientResize, Size: s.local}); err != nil {
				return err
			}
			return s.repaint(send)
		}
		if s.again {
			s.again = false
			return s.repaint(send)
		}
	case ptyprotocol.ServerOutput:
		switch s.paint {
		case paintWaiting:
			return nil
		case paintLive:
			data := s.switches.filter(frame.Data)
			again := s.switches.reset || s.switches.left && s.stale
			s.switches.reset, s.switches.left = false, false
			if again {
				if err := s.repaint(send); err != nil {
					return err
				}
			}
			return fullWrite(output, data)
		default:
			return errTerminalProtocol
		}
	case ptyprotocol.ServerResized:
		back := s.away && frame.Size == s.local
		s.away = frame.Size != s.local
		s.stale = s.stale || s.switches.alternate
		if back {
			return s.repaint(send)
		}
	default:
		return errTerminalProtocol
	}
	return nil
}

// screenSwitches passes terminal output on byte for byte, also the member's
// switches to its alternate screen and back, which it follows. It keeps back
// only what would erase the outer terminal's history: erase-saved-lines
// (CSI 3 J, however its number is written), and a full reset (ESC c), which a repaint replaces.
type screenSwitches struct {
	held      []byte
	alternate bool
	// left and reset are set until the reader clears them.
	left, reset bool
}

func (s *screenSwitches) filter(input []byte) []byte {
	result := make([]byte, 0, len(input))
	for _, ch := range input {
		var fits bool
		switch len(s.held) {
		case 0:
			fits = ch == 0x1b
		case 1:
			fits = ch == '['
		default:
			fits = len(s.held) < 32 && (ch >= '0' && ch <= '9' || ch == ';' || ch == '?' && len(s.held) == 2)
		}
		if fits {
			s.held = append(s.held, ch)
			continue
		}
		held := string(s.held)
		s.held = s.held[:0]
		switch {
		case held == "\x1b" && ch == 'c':
			s.reset, s.alternate = true, false
			result = append(result, resetInputModes+"\x1b[?1049l\x1b[?25h"...)
			continue
		case ch == 'J' && erasesSavedLines(held):
			continue
		case strings.HasPrefix(held, "\x1b[?") && (ch == 'h' || ch == 'l'):
			for param := range strings.SplitSeq(held[3:], ";") {
				if param == "47" || param == "1047" || param == "1049" {
					s.left = s.left || s.alternate && ch == 'l'
					s.alternate = ch == 'h'
				}
			}
		}
		result = append(result, held...)
		if ch == 0x1b {
			s.held = append(s.held, ch)
		} else {
			result = append(result, ch)
		}
	}
	return result
}

// erasesSavedLines reads the number of an erase in display (CSI n J, or its
// selective form CSI ? n J) as a terminal does: leading zeros do not matter.
func erasesSavedLines(held string) bool {
	params, control := strings.CutPrefix(held, "\x1b[")
	first, _, _ := strings.Cut(strings.TrimPrefix(params, "?"), ";")
	number, err := strconv.Atoi(first)
	return control && err == nil && number == 3
}
