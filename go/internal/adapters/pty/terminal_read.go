//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/internal/vt100"
)

// TerminalReadLimit is native pty/terminal.rs READ_LIMIT: a larger snapshot
// fails whole.
const TerminalReadLimit = 1024 * 1024

// terminalReadWait is native READ_WAIT for the whole read.
const terminalReadWait = time.Second

var (
	// ErrTerminalReadNotFound is native ReadError::NotFound.
	ErrTerminalReadNotFound = errors.New("no running terminal has this id")
	// ErrTerminalReadTooLarge is native ReadError::TooLarge.
	ErrTerminalReadTooLarge = errors.New("the terminal screen is larger than the read limit")
)

// TerminalScreen is native ScreenText: the visible screen, one line per row,
// trailing spaces trimmed, without scrollback.
type TerminalScreen struct {
	Cols, Rows uint16
	CursorRow  uint16
	CursorCol  uint16
	Lines      []string
}

// ReadTerminalScreen is native pty/terminal.rs read: one Hello, one
// Snapshot and a Detach on extra terminal id's socket. It never resizes,
// types into or takes the terminal. Any other failure is unavailability,
// whose text names the cause.
func ReadTerminalScreen(ctx context.Context, root home.Root, id string) (TerminalScreen, error) {
	// Native validate: an id whose socket path cannot fit is not found.
	if !IsAuxiliaryID(id) || len(auxiliarySocket(root, id)) > 100 {
		return TerminalScreen{}, ErrTerminalReadNotFound
	}
	ctx, cancel := context.WithTimeout(ctx, terminalReadWait)
	defer cancel()
	client, err := dialVerifiedPTY(ctx, auxiliarySocket(root, id), 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || sys.SocketConnectionRefused(err) {
			return TerminalScreen{}, ErrTerminalReadNotFound
		}
		if errors.Is(err, ErrTerminalUnverified) {
			err = errors.New("the supervisor belongs to a different user")
		}
		return TerminalScreen{}, err
	}
	defer client.Close()
	var screen TerminalScreen
	err = client.withDeadline(ctx, func() error {
		if err := client.readHandshake(); err != nil {
			return err
		}
		if err := client.send(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientSnapshot}); err != nil {
			return err
		}
		var err error
		screen, err = client.readSnapshot()
		_ = client.send(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientDetach})
		return err
	})
	if errors.Is(err, context.DeadlineExceeded) {
		err = errors.New("the terminal did not send its screen in time")
	}
	return screen, err
}

// readHandshake is native Connection::handshake_until.
func (c *TerminalConnection) readHandshake() error {
	sent := c.send(ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientHello, Version: ptyprotocol.Version})
	answer, err := c.receive()
	if sent != nil && (err != nil || answer.Tag != ptyprotocol.ServerRefused) {
		return sent
	}
	switch {
	case errors.Is(err, io.EOF):
		return ErrTerminalReadNotFound
	case err != nil:
		return err
	case answer.Tag == ptyprotocol.ServerWelcome && answer.Version == ptyprotocol.Version:
		return nil
	case answer.Tag == ptyprotocol.ServerRefused:
		// Native formats the reason with Debug: its variant name.
		reasons := map[ptyprotocol.Refusal]string{ptyprotocol.RefusalVersion: "Version",
			ptyprotocol.RefusalHandshake: "Handshake", ptyprotocol.RefusalOwner: "Owner", ptyprotocol.RefusalFull: "Full"}
		return fmt.Errorf("the supervisor refused the connection: %s", reasons[answer.Refusal])
	default:
		return errors.New("unexpected first frame")
	}
}

func (c *TerminalConnection) readSnapshot() (TerminalScreen, error) {
	var bytes []byte
	started := false
	for {
		message, err := c.receive()
		if errors.Is(err, io.EOF) {
			return TerminalScreen{}, ErrTerminalReadNotFound
		}
		if err != nil {
			return TerminalScreen{}, err
		}
		switch message.Tag {
		case ptyprotocol.ServerSnapshotStart:
			// A second start discards a snapshot not yet complete.
			started, bytes = true, bytes[:0]
		case ptyprotocol.ServerSnapshotData:
			if !started {
				continue
			}
			if len(bytes)+len(message.Data) > TerminalReadLimit {
				return TerminalScreen{}, ErrTerminalReadTooLarge
			}
			bytes = append(bytes, message.Data...)
		case ptyprotocol.ServerSnapshotEnd:
			if started {
				return terminalScreenFromSnapshot(message.Size, bytes), nil
			}
		case ptyprotocol.ServerExited:
			// An extra terminal ends with its shell.
			return TerminalScreen{}, ErrTerminalReadNotFound
		case ptyprotocol.ServerEvicted, ptyprotocol.ServerRefused:
			return TerminalScreen{}, errors.New("the terminal dropped this reader")
		}
		// Output before the snapshot is superseded by it.
	}
}

// terminalScreenFromSnapshot applies a snapshot to an empty terminal of its
// size, as a stream view does. Cell text is untrusted: control, bidi and
// hidden format characters are dropped.
func terminalScreenFromSnapshot(size ptyprotocol.Size, snapshot []byte) TerminalScreen {
	parser := vt100.New(max(size.Rows, 1), max(size.Cols, 1))
	parser.Feed(snapshot)
	screen := parser.Screen()
	row, col := screen.Cursor()
	result := TerminalScreen{Cols: size.Cols, Rows: size.Rows, CursorRow: row, CursorCol: col}
	for _, line := range screen.Rows() {
		result.Lines = append(result.Lines, strings.TrimRightFunc(ptyprotocol.SanitizeOutput([]byte(line)), unicode.IsSpace))
	}
	return result
}
