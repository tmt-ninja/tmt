//go:build darwin || linux

package cli

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// A stop that keeps the pane answers only once the built-in supervisor no longer
// reports the stopped program running: a remove right after it reads that report
// while the launcher is still exiting, and could not tell what it saw (#8865).
func TestStopWaitsForTheBuiltInSupervisorToRecordTheEnd(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "tmt-stop-") // socket paths are short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Mkdir(filepath.Join(dir, "pty"), 0o700); err != nil {
		t.Fatal(err)
	}
	pane := "pty_" + strings.Repeat("ab", 16)
	socket := filepath.Join(dir, "pty", pane+".sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		t.Fatal(err)
	}
	var inspected atomic.Int32
	served := make(chan struct{})
	t.Cleanup(func() { _ = listener.Close(); <-served })
	go func() {
		defer close(served)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			serveEndingSupervisor(conn, &inspected)
		}
	}()

	binding := core.Binding{PaneID: pane, PanePID: 2,
		Server: core.ServerEvidence{Host: "pty", Socket: socket, PID: uint64(os.Getpid())}}
	application{}.finishAPIStop(t.Context(), false, stopReport{Outcome: "stopped"}, core.Identity{ID: "identity"}, binding,
		&stopAPIFence{root: home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}})
	if got := inspected.Load(); got != 3 {
		t.Fatalf("stop answered after %d reports, want the third, which says ended", got)
	}
}

// serveEndingSupervisor answers one connection: the program runs on the first
// two reports and has ended from the third on.
func serveEndingSupervisor(conn net.Conn, inspected *atomic.Int32) {
	defer conn.Close()
	decoder := ptyprotocol.NewDecoder()
	buffer := make([]byte, 4096)
	for {
		n, err := conn.Read(buffer)
		if err != nil || decoder.Push(buffer[:n]) != nil {
			return
		}
		for {
			message, ready, err := decoder.NextClient()
			if err != nil || !ready {
				break
			}
			var reply ptyprotocol.ServerMessage
			switch message.Tag {
			case ptyprotocol.ClientHello:
				size, _ := ptyprotocol.NewSize(20, 3)
				reply = ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerWelcome, Version: ptyprotocol.Version, Size: size}
			case ptyprotocol.ClientControl:
				state := ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: uint32(os.Getpid()), PanePID: 2}
				if inspected.Add(1) >= 3 {
					state.Ended = &ptyprotocol.Exit{}
				}
				reply = ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerControl, Control: &state}
			default:
				continue
			}
			if _, err := conn.Write(reply.Encode()); err != nil {
				return
			}
		}
	}
}
