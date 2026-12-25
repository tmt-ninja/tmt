//go:build darwin || linux

package pty

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// The supervisor answers "running" just before its program ends (#8995). The
// terminal is closed all the same, but only while it is still the one of the
// binding that the member left.
func TestALeftTerminalClosesWhileItsProgramEnds(t *testing.T) {
	for _, test := range []struct {
		name                  string
		shell, another, close bool
		want                  LeftMember
	}{
		{name: "the program that the move stopped", close: true},
		{name: "a shell that a person opened", shell: true, want: LeftShell},
		{name: "a program started there since", another: true, want: LeftTaken},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir, err := os.MkdirTemp("", "tmtgo-lm-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.RemoveAll(dir) })
			socket := filepath.Join(dir, "pty", "member.sock")
			if err := os.Mkdir(filepath.Dir(socket), 0o700); err != nil {
				t.Fatal(err)
			}
			listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			if err := os.Chmod(socket, 0o600); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			child := exec.CommandContext(ctx, "/bin/sleep", "30")
			if err := child.Start(); err != nil {
				t.Fatal(err)
			}
			pid, program := os.Getpid(), child.Process.Pid
			starts, err := (runtime.Observer{Process: process.Runner{}}).ObserveStarts(ctx, []int{pid, program})
			if err != nil {
				t.Fatal(err)
			}
			identity := core.Identity{ID: "identity", Name: "Member", CanonicalName: "member"}
			start := starts[program].Start
			binding := core.Binding{ID: "binding", IdentityID: identity.ID, PaneID: "member", PanePID: uint64(program),
				PaneIncarnation: &start, Server: core.ServerEvidence{Host: "pty", ID: "member", Socket: socket,
					PID: uint64(pid), StartTime: starts[pid].Start}}
			there := binding
			if test.another {
				there.ID = "another"
			}
			wire := there.Marker(identity)
			marker, err := json.Marshal(driverprotocol.Marker{Name: string(wire.Name), CanonicalName: wire.CanonicalName,
				IdentityID: string(wire.IdentityID), BindingID: string(wire.BindingID), ServerID: wire.ServerID, PanePID: wire.PanePID})
			if err != nil {
				t.Fatal(err)
			}
			raw := string(marker)
			closed := make(chan struct{}, 1)
			go func() {
				var exit *ptyprotocol.Exit
				for {
					conn, err := listener.AcceptUnix()
					if err != nil {
						return
					}
					peer, err := newMemberPeer(conn, time.Now(), false)
					if err != nil || peer == nil {
						_ = conn.Close()
						continue
					}
					_ = peer.send(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerWelcome, Version: ptyprotocol.Version,
						Size: ptyprotocol.Size{Cols: 80, Rows: 24}})
					for {
						request, err := peer.receive()
						if err != nil || request.Control == nil {
							break
						}
						reply := ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyApplied, Applied: true}
						if request.Control.Tag == ptyprotocol.ControlInspect {
							reply = ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyState, Marker: &raw, SupervisorPID: uint32(pid),
								PanePID: uint32(program), Shell: test.shell, Ended: exit}
							if exit == nil && !test.shell {
								// The answer still names it, and its reader finds it gone.
								_ = child.Process.Kill()
								_ = child.Wait()
								exit = &ptyprotocol.Exit{}
							}
						} else if request.Control.Tag == ptyprotocol.ControlClose {
							closed <- struct{}{}
						}
						_ = peer.send(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerControl, Control: &reply})
					}
					_ = conn.Close()
				}
			}()
			result := make(chan LeftMember, 1)
			call, stop := context.WithCancel(ctx)
			defer stop()
			go func() {
				result <- CloseLeftMember(call, home.Root{Dir: dir}, identity, binding)
			}()
			if test.close {
				select {
				case <-closed:
				case <-ctx.Done():
					t.Fatal("the terminal was not asked to close")
				}
				// This test is the supervisor and does not end.
				stop()
				<-result
				return
			}
			if left := <-result; left != test.want {
				t.Fatalf("left = %v, want %v", left, test.want)
			}
			select {
			case <-closed:
				t.Fatal("a terminal that is not the member's old one was asked to close")
			default:
			}
		})
	}
}
