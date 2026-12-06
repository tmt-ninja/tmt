//go:build darwin || linux

package pty

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// fakeTerminalSupervisor answers one reader on a private extra terminal
// socket with replies after the Hello and records every client frame.
func fakeTerminalSupervisor(t *testing.T, replies func(snapshot bool) []ptyprotocol.ServerMessage) (string, func() []ptyprotocol.ClientMessageKind) {
	t.Helper()
	root := shortMemberRoot(t)
	dir := filepath.Join(root.Dir, "pty")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	id := "term_" + strings.Repeat("ab", 16)
	listener, err := net.Listen("unix", filepath.Join(dir, id+".sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if err := os.Chmod(filepath.Join(dir, id+".sock"), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan []ptyprotocol.ClientMessageKind, 1)
	go func() {
		var seen []ptyprotocol.ClientMessageKind
		defer func() { done <- seen }()
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		decoder := ptyprotocol.NewDecoder()
		buffer := make([]byte, 4096)
		for {
			n, err := conn.Read(buffer)
			if n > 0 && decoder.Push(buffer[:n]) != nil {
				return
			}
			for {
				message, ready, err := decoder.NextClient()
				if err != nil || !ready {
					break
				}
				seen = append(seen, message.Tag)
				var out []ptyprotocol.ServerMessage
				switch message.Tag {
				case ptyprotocol.ClientHello:
					size, _ := ptyprotocol.NewSize(20, 3)
					out = append([]ptyprotocol.ServerMessage{{Tag: ptyprotocol.ServerWelcome, Version: ptyprotocol.Version, Size: size}}, replies(false)...)
				case ptyprotocol.ClientSnapshot:
					out = replies(true)
				}
				for _, reply := range out {
					if _, err := conn.Write(reply.Encode()); err != nil {
						return
					}
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return root.Dir + "|" + id, func() []ptyprotocol.ClientMessageKind { _ = listener.Close(); return <-done }
}

// TestReadTerminalScreenOnlyHelloSnapshotDetach is native pty/terminal.rs
// read: the screen of a snapshot applied to an empty terminal of its size,
// rows trimmed and sanitized, and a reader that never resizes, types or
// takes the terminal; a larger snapshot fails whole; an exit is not found.
func TestReadTerminalScreenOnlyHelloSnapshotDetach(t *testing.T) {
	size, _ := ptyprotocol.NewSize(20, 3)
	screen := []byte("\x1b[2J\x1b[Hpre\r\n  \x1b[31mred\x1b[0m   \r\nzw​sp\x1b[2;4H")
	world, frames := fakeTerminalSupervisor(t, func(snapshot bool) []ptyprotocol.ServerMessage {
		if !snapshot {
			return []ptyprotocol.ServerMessage{{Tag: ptyprotocol.ServerOutput, Data: []byte("superseded")}}
		}
		return []ptyprotocol.ServerMessage{
			{Tag: ptyprotocol.ServerSnapshotStart}, {Tag: ptyprotocol.ServerSnapshotData, Data: []byte("discarded")},
			{Tag: ptyprotocol.ServerSnapshotStart}, {Tag: ptyprotocol.ServerSnapshotData, Data: screen},
			{Tag: ptyprotocol.ServerSnapshotEnd, Size: size},
		}
	})
	dir, id, _ := strings.Cut(world, "|")
	got, err := ReadTerminalScreen(t.Context(), rootAt(dir), id)
	if err != nil {
		t.Fatal(err)
	}
	want := TerminalScreen{Cols: 20, Rows: 3, CursorRow: 1, CursorCol: 3, Lines: []string{"pre", "  red", "zwsp"}}
	if got.Cols != want.Cols || got.Rows != want.Rows || got.CursorRow != want.CursorRow || got.CursorCol != want.CursorCol ||
		!slices.Equal(got.Lines, want.Lines) {
		t.Fatalf("screen = %+v; want %+v", got, want)
	}
	if seen := frames(); !slices.Equal(seen, []ptyprotocol.ClientMessageKind{ptyprotocol.ClientHello, ptyprotocol.ClientSnapshot, ptyprotocol.ClientDetach}) {
		t.Fatalf("reader sent %v", seen)
	}

	world, frames = fakeTerminalSupervisor(t, func(snapshot bool) []ptyprotocol.ServerMessage {
		if !snapshot {
			return nil
		}
		chunk := make([]byte, ptyprotocol.MaxOutput)
		var out []ptyprotocol.ServerMessage
		out = append(out, ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerSnapshotStart})
		for range TerminalReadLimit/len(chunk) + 1 {
			out = append(out, ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerSnapshotData, Data: chunk})
		}
		return out
	})
	dir, id, _ = strings.Cut(world, "|")
	if _, err := ReadTerminalScreen(t.Context(), rootAt(dir), id); !errors.Is(err, ErrTerminalReadTooLarge) {
		t.Fatalf("oversized snapshot = %v", err)
	}
	frames()

	world, frames = fakeTerminalSupervisor(t, func(snapshot bool) []ptyprotocol.ServerMessage {
		if !snapshot {
			return nil
		}
		return []ptyprotocol.ServerMessage{{Tag: ptyprotocol.ServerExited}}
	})
	dir, id, _ = strings.Cut(world, "|")
	if _, err := ReadTerminalScreen(t.Context(), rootAt(dir), id); !errors.Is(err, ErrTerminalReadNotFound) {
		t.Fatalf("exited terminal = %v", err)
	}
	frames()
	if _, err := ReadTerminalScreen(t.Context(), rootAt(dir), "term_"+strings.Repeat("0", 32)); !errors.Is(err, ErrTerminalReadNotFound) {
		t.Fatalf("absent terminal = %v", err)
	}
	if _, err := ReadTerminalScreen(t.Context(), rootAt(dir), "member_1"); !errors.Is(err, ErrTerminalReadNotFound) {
		t.Fatalf("malformed id = %v", err)
	}
}

func rootAt(dir string) home.Root { return home.Root{Dir: dir} }
