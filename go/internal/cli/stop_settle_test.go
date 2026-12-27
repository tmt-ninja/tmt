//go:build darwin || linux

package cli

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// A stop that keeps the pane answers only once the built-in supervisor no longer
// reports the stopped program running: a remove right after it reads that report
// while the launcher is still exiting, and could not tell what it saw (#8865).
func TestStopWaitsForTheBuiltInSupervisorToRecordTheEnd(t *testing.T) {
	dir := shortTestDir(t)
	supervisor := &endingSupervisor{program: 2}
	pane, socket := supervisor.serve(t, dir)
	binding := core.Binding{PaneID: pane, PanePID: 2,
		Server: core.ServerEvidence{Host: "pty", Socket: socket, PID: uint64(os.Getpid())}}
	application{}.finishAPIStop(t.Context(), false, stopReport{Outcome: "stopped"}, core.Identity{ID: "identity"}, binding,
		&stopAPIFence{root: home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}})
	if got := supervisor.inspected.Load(); got != 3 {
		t.Fatalf("stop answered after %d reports, want the third, which says ended", got)
	}
}

// An agent that ended by itself leaves the same report behind for a moment. A
// remove in it closes the terminal like any later one (#9587).
func TestRemoveRightAfterTheAgentEndedClosesItsTerminal(t *testing.T) {
	const identity, bound = "45b3c40b-195f-4800-91d0-1e04045ffc32", "ba7df390-63bb-41b5-ad6f-25f403780080"
	for name, remove := range map[string]func(t *testing.T, b bindingCLI, entry bindingEntry) (code int, answer string){
		"rm": func(t *testing.T, b bindingCLI, _ bindingEntry) (int, string) {
			report := b.remove(t.Context(), "Member", true)
			raw, err := json.Marshal(report.JSON())
			if err != nil {
				t.Fatal(err)
			}
			return report.ExitStatus(), string(raw)
		},
		"api": func(t *testing.T, b bindingCLI, entry bindingEntry) (int, string) {
			result, fault := removeIdentityAPI(t.Context(), b.root, b, *entry.identity, entry.binding, &identityActionResult{}, nil)
			if fault != nil {
				return 1, fault.Message
			}
			raw, err := json.Marshal(result)
			if err != nil {
				t.Fatal(err)
			}
			return 0, string(raw)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			root := storagetest.Seed(t, filepath.Join(shortTestDir(t), "go"))
			// The program is gone for whoever looks, and still in the reports.
			program := exec.Command("/bin/sleep", "30")
			if err := program.Start(); err != nil {
				t.Fatal(err)
			}
			pid := program.Process.Pid
			starts, err := (runtime.Observer{Process: process.Runner{}}).ObserveStarts(t.Context(), []int{os.Getpid(), pid})
			_ = program.Process.Kill()
			_ = program.Wait()
			if err != nil {
				t.Fatal(err)
			}
			marker, err := json.Marshal(driverprotocol.Marker{Name: "Member", CanonicalName: "member", IdentityID: identity,
				BindingID: bound, ServerID: "server", PanePID: uint64(pid)})
			if err != nil {
				t.Fatal(err)
			}
			supervisor := &endingSupervisor{program: uint32(pid), marker: new(string(marker))}
			pane, socket := supervisor.serve(t, root.Dir)
			db, err := sql.Open("sqlite", root.Database)
			if err != nil {
				t.Fatal(err)
			}
			_, err = db.ExecContext(t.Context(), `INSERT INTO identities(id,name,canonical_name,created_at,updated_at)
				VALUES(?1,'Member','member','1','1');
				INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
					pane_pid,pane_incarnation,bound_at,last_verified_at,runtime_state,runtime_pid,runtime_start_identity)
				VALUES(?2,?1,'pty',?3,'server',?4,?5,?6,?7,?8,'1','1','ended',?7,?8)`,
				identity, bound, pane, socket, os.Getpid(), starts[os.Getpid()].Start, pid, starts[pid].Start)
			if err := errors.Join(err, db.Close()); err != nil {
				t.Fatal(err)
			}
			store, err := storage.Open(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			binder := newBindingCLI(store, func(string) (string, bool) { return "", false })
			binder.root = root
			entry, err := binder.findEntry(t.Context(), "Member")
			if err != nil || entry.binding == nil {
				t.Fatalf("%+v %v", entry, err)
			}
			code, answer := remove(t, binder, entry)
			if code != 0 || strings.Contains(answer, "stays open") || !supervisor.closed.Load() {
				t.Fatalf("remove = %d %s; asked to close: %t", code, answer, supervisor.closed.Load())
			}
		})
	}
}

func shortTestDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "tmt-stop-") // socket paths are short
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

// endingSupervisor reports its program running on the first two reports and
// ended from the third on.
type endingSupervisor struct {
	program   uint32
	marker    *string
	inspected atomic.Int32
	closed    atomic.Bool
}

func (s *endingSupervisor) serve(t *testing.T, dir string) (pane, socket string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "pty"), 0o700); err != nil {
		t.Fatal(err)
	}
	pane = "pty_" + strings.Repeat("ab", 16)
	socket = filepath.Join(dir, "pty", pane+".sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		t.Fatal(err)
	}
	served := make(chan struct{})
	t.Cleanup(func() { _ = listener.Close(); <-served })
	go func() {
		defer close(served)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			s.answer(conn)
		}
	}()
	return pane, socket
}

func (s *endingSupervisor) answer(conn net.Conn) {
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
				state := ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyApplied, Applied: true}
				switch message.Control.Tag {
				case ptyprotocol.ControlInspect:
					state = ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, SupervisorPID: uint32(os.Getpid()), PanePID: s.program, Marker: s.marker}
					if s.inspected.Add(1) >= 3 {
						state.Ended = &ptyprotocol.Exit{}
					}
				case ptyprotocol.ControlCapabilities:
					state = ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyCapabilities, CapClose: true}
				case ptyprotocol.ControlClose:
					s.closed.Store(true)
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
