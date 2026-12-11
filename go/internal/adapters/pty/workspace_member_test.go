//go:build darwin || linux

package pty

import (
	"context"
	"encoding/json"
	"errors"
	"io"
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

func TestWorkspaceMemberObservationSendsOnlyHelloAndInspect(t *testing.T) {
	dir, err := os.MkdirTemp("/tmp", "tmtgo-wm-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	root := home.Root{Dir: dir}
	socket := filepath.Join(dir, "pty", "member.sock")
	if err := os.Mkdir(filepath.Dir(socket), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, "/bin/sh", "-c", "read line")
	child.Dir = t.TempDir()
	cwd, err := filepath.EvalSymlinks(child.Dir)
	if err != nil {
		t.Fatal(err)
	}
	input, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
	pid, program := os.Getpid(), child.Process.Pid
	observer := runtime.Observer{Process: process.Runner{}}
	starts, err := observer.ObserveStarts(ctx, []int{pid, program})
	if err != nil || len(starts) != 2 {
		t.Fatalf("fixture processes = %+v, %v", starts, err)
	}
	identity := core.Identity{ID: "identity", Name: "Member", CanonicalName: "member"}
	start := starts[program].Start
	binding := core.Binding{ID: "binding", IdentityID: identity.ID, PaneID: "member", PanePID: uint64(program),
		PaneIncarnation: &start, Server: core.ServerEvidence{Host: "pty", ID: "member", Socket: socket,
			PID: uint64(pid), StartTime: starts[pid].Start}}
	wire := binding.Marker(identity)
	marker, err := json.Marshal(driverprotocol.Marker{Name: string(wire.Name), CanonicalName: wire.CanonicalName,
		IdentityID: string(wire.IdentityID), BindingID: string(wire.BindingID), ServerID: wire.ServerID, PanePID: wire.PanePID})
	if err != nil {
		t.Fatal(err)
	}
	raw := string(marker)
	if observed, err := ObserveMemberState(ctx, home.Root{Dir: dir + "-different"}, identity, binding); observed.State != MemberUnobserved || err != nil {
		t.Fatalf("different root admitted peer: %+v, %v", observed, err)
	}

	for _, test := range []struct {
		name           string
		state          MemberState
		shell, paused  bool
		ended          *ptyprotocol.Exit
		badIncarnation bool
	}{
		{name: "running", state: MemberRunning},
		{name: "paused", state: MemberRunning, paused: true},
		{name: "ended", state: MemberEnded, ended: &ptyprotocol.Exit{}},
		{name: "shell", state: MemberShell, shell: true},
		{name: "wrong start", state: MemberUnobserved, badIncarnation: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			target := binding
			if test.badIncarnation {
				wrong := "wrong incarnation"
				target.PaneIncarnation = &wrong
			}
			type outcome struct {
				observation MemberObservation
				err         error
			}
			result := make(chan outcome, 1)
			go func() {
				observed, err := ObserveMemberState(ctx, root, identity, target)
				result <- outcome{observed, err}
			}()
			deadline, _ := ctx.Deadline()
			if err := listener.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			conn, err := listener.AcceptUnix()
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			peer, err := newMemberPeer(conn, time.Now(), false)
			if err != nil || peer == nil {
				t.Fatalf("fixture handshake: %v", err)
			}
			if err := conn.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			if err := peer.send(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerWelcome, Version: ptyprotocol.Version,
				Size: ptyprotocol.Size{Cols: 80, Rows: 24}}); err != nil {
				t.Fatal(err)
			}
			request, err := peer.receive()
			if err != nil || request.Tag != ptyprotocol.ClientControl || request.Control == nil ||
				request.Control.Tag != ptyprotocol.ControlInspect {
				t.Fatalf("observation request = %+v, %v", request, err)
			}
			if err := peer.send(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerControl, Control: &ptyprotocol.ControlReply{
				Tag: ptyprotocol.ReplyState, Marker: &raw, SupervisorPID: uint32(pid), PanePID: uint32(program),
				Paused: test.paused, Ended: test.ended, Shell: test.shell,
			}}); err != nil {
				t.Fatal(err)
			}
			if more, err := peer.receive(); !errors.Is(err, io.EOF) {
				t.Fatalf("read-only observer sent another command: %+v, %v", more, err)
			}
			got := <-result
			if got.err != nil || got.observation.State != test.state ||
				got.observation.Paused != test.paused {
				t.Fatalf("member observation = %+v, %v", got.observation, got.err)
			}
			if got.observation.State == MemberRunning {
				if got.observation.Cwd == nil || *got.observation.Cwd != cwd {
					t.Fatalf("cwd = %v, want %q", got.observation.Cwd, cwd)
				}
				if got.observation.Program == nil || *got.observation.Program != (core.ProcessIncarnation{
					PID: uint64(program), StartIdentity: start,
				}) {
					t.Fatalf("inexact program evidence = %+v", got.observation.Program)
				}
			} else if got.observation.Program != nil || got.observation.Cwd != nil {
				t.Fatalf("unverified program admitted: %+v", got.observation.Program)
			}
		})
	}
}
