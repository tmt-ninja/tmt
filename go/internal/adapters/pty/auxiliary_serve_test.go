//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func TestAuxiliarySupervisorFencesRunAndSettlesClose(t *testing.T) {
	// Native pty::tests checks the owner's exact incarnation before accepting a
	// command and refuses to publish a binding into an extra terminal.
	root := shortMemberRoot(t)
	const id = "term_3100477f93aa4621ba06dc93221d0246"
	owner := auxiliaryTestOwner(t)
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	ready := make(chan uint32, 1)
	done := make(chan error, 1)
	go func() {
		done <- ServeAuxiliary(ctx, root, id, ptyprotocol.Size{Cols: 80, Rows: 24}, ports.ProcessSpec{
			Path: "/bin/bash", Dir: root.Dir, Args: []string{"--noprofile", "--norc", "-c", "printf READY; read line; printf '[%s]\\n' \"$line\"; read next"},
		}, owner, func(pid uint32) error { ready <- pid; return nil })
	}()
	var child uint32
	select {
	case child = <-ready:
	case err := <-done:
		t.Fatalf("auxiliary startup: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	address := &net.UnixAddr{Net: "unix", Name: filepath.Join(root.Dir, "pty", id+".sock")}
	client := connectMemberService(t, address)
	request := func(tag ptyprotocol.ControlKind) ptyprotocol.ControlReply {
		reply, err := client.control(ptyprotocol.Control{Tag: tag})
		if err != nil {
			t.Fatal(err)
		}
		return reply
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !strings.Contains(request(ptyprotocol.ControlCapture).Text, "READY") {
		select {
		case <-ticker.C:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if cap := request(ptyprotocol.ControlCapabilities); !cap.CapTerminal || !cap.CapTermDetail || !cap.CapTermRun || !cap.CapClose || cap.CapRelaunch {
		t.Fatalf("auxiliary capabilities: %+v", cap)
	}
	if detail := request(ptyprotocol.ControlTerminalDetail); detail.Tag != ptyprotocol.ReplyTerminalDetail || detail.Owner != string(owner.Identity) ||
		detail.CreatedMs != owner.CreatedMs || detail.Busy || detail.ShellName == nil || *detail.ShellName != "bash" || detail.ProgramName != nil {
		t.Fatalf("auxiliary detail: %+v", detail)
	}
	if refused := memberControl(t, client, ptyprotocol.Control{
		Tag: ptyprotocol.ControlPublish, PanePID: 1, Key: "fixture", Marker: "marker",
	}); refused.Tag != ptyprotocol.ReplyError {
		t.Fatalf("binding publication: %+v", refused)
	}
	work := ptyprotocol.Control{Tag: ptyprotocol.ControlTerminalRun, Owner: string(owner.Identity),
		MemberPID: uint64(owner.Member.PID) + 1, MemberStart: owner.Member.Start, Command: "auxiliary-verified"}
	if stale := memberControl(t, client, work); stale.Tag != ptyprotocol.ReplyTerminalRan || stale.TerminalRan != ptyprotocol.TerminalRunStale {
		t.Fatalf("wrong incarnation: %+v", stale)
	}
	work.MemberPID--
	if submitted := memberControl(t, client, work); submitted.Tag != ptyprotocol.ReplyTerminalRan || submitted.TerminalRan != ptyprotocol.TerminalRunSubmitted {
		t.Fatalf("exact shell submission: %+v (kernel image %q; expected %q)", submitted, sys.ProcessExecutable(int(child)), auxiliaryShellImage("/bin/bash"))
	}
	var output strings.Builder
	for !strings.Contains(output.String(), "[auxiliary-verified]") {
		frame, err := client.receive()
		if err != nil || frame.Tag != ptyprotocol.ServerOutput {
			t.Fatalf("terminal input was not delivered: %+v, %v", frame, err)
		}
		output.Write(frame.Data)
	}
	// An independent authenticated client gets its own ordered close reply,
	// unaffected by the echo/output already queued for the first client.
	closer := connectMemberService(t, address)
	closed := memberControl(t, closer, ptyprotocol.Control{Tag: ptyprotocol.ControlClose})
	if closed.Tag != ptyprotocol.ReplyApplied || !closed.Applied {
		t.Fatalf("close: %+v", closed)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := os.Lstat(address.Name); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("auxiliary socket remained after close: %v", err)
	}
}

func TestAuxiliarySupervisorClosesOnReusedOwnerOrShellExit(t *testing.T) {
	for _, exit := range []string{"different start", "shell exits"} {
		t.Run(exit, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			root := shortMemberRoot(t)
			const id = "term_3100477f93aa4621ba06dc93221d0247"
			owner := auxiliaryTestOwner(t)
			command := "exit 0"
			if exit == "different start" {
				owner.Member.Start = "ps-v1:Sat Jan 1 00:00:00 2000"
				command = "read hold"
			}
			err := ServeAuxiliary(ctx, root, id, ptyprotocol.Size{Cols: 80, Rows: 24}, ports.ProcessSpec{
				Path: "/bin/bash", Dir: root.Dir, Args: []string{"--noprofile", "--norc", "-c", command},
			}, owner, func(uint32) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			for _, suffix := range []string{".sock", ".lock"} {
				if _, err := os.Lstat(filepath.Join(root.Dir, "pty", id+suffix)); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("auxiliary %s remained: %v", suffix, err)
				}
			}
		})
	}
}

func auxiliaryTestOwner(t *testing.T) AuxiliaryOwner {
	t.Helper()
	observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(t.Context(), os.Getpid())
	if err != nil || observed.State != runtime.Alive {
		t.Fatalf("fixture owner: %+v %v", observed, err)
	}
	return AuxiliaryOwner{Identity: "c6fe6ab1-dd9a-4f4c-8910-f8a03277413a", Member: observed.Incarnation, CreatedMs: 42}
}
