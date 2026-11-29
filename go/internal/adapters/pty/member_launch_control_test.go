//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestMemberLaunchWaitsForListenerAndExactReadyMarker(t *testing.T) {
	address, pid := launchControlFixture(t)
	wrapper := connectMemberService(t, address)
	launcher := connectMemberService(t, address)
	wait := ptyprotocol.Control{Tag: ptyprotocol.ControlWaitLauncher}
	await := ptyprotocol.Control{Tag: ptyprotocol.ControlAwaitLaunch}
	inspect := ptyprotocol.Control{Tag: ptyprotocol.ControlInspect}
	sendMemberFrame(t, wrapper, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientControl, Control: &wait})
	if state := memberControl(t, wrapper, inspect); state.Tag != ptyprotocol.ReplyState {
		t.Fatalf("wrapper was not waiting for a listener: %+v", state)
	}
	sendMemberFrame(t, launcher, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientControl, Control: &await})
	wake := readMemberLaunchReply(t, wrapper)
	if wake.Tag != ptyprotocol.ReplyApplied || !wake.Applied {
		t.Fatalf("wrapper was not released on listener admission: %+v", wake)
	}
	if ready := memberControl(t, wrapper, ptyprotocol.Control{Tag: ptyprotocol.ControlLaunchReady, PanePID: pid + 1}); ready.Applied {
		t.Fatal("different member completed launch")
	}
	if state := memberControl(t, launcher, inspect); state.Tag != ptyprotocol.ReplyState {
		t.Fatalf("launch was released by wrong PID: %+v", state)
	}
	const marker = "exact committed binding"
	publish := ptyprotocol.Control{Tag: ptyprotocol.ControlPublishIf, PanePID: pid, Key: "binding", Marker: marker}
	if !memberControl(t, wrapper, publish).Applied ||
		!memberControl(t, wrapper, ptyprotocol.Control{Tag: ptyprotocol.ControlLaunchReady, PanePID: pid}).Applied {
		t.Fatal("exact launch readiness was refused")
	}
	outcome := readMemberLaunchReply(t, launcher)
	if outcome.Tag != ptyprotocol.ReplyLaunched || outcome.Text != marker {
		t.Fatalf("launch receipt = %+v", outcome)
	}
	if outcome := memberControl(t, launcher, await); outcome.Tag != ptyprotocol.ReplyLaunched || outcome.Text != marker {
		t.Fatalf("later read = %+v", outcome)
	}
}

func TestMemberPendingLauncherWaitEndsWithTheProgram(t *testing.T) {
	address, _ := launchControlFixture(t)
	wrapper := connectMemberService(t, address)
	wait := ptyprotocol.Control{Tag: ptyprotocol.ControlWaitLauncher}
	sendMemberFrame(t, wrapper, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientControl, Control: &wait})
	if state := memberControl(t, wrapper, ptyprotocol.Control{Tag: ptyprotocol.ControlInspect}); state.Tag != ptyprotocol.ReplyState {
		t.Fatalf("wait completed before exit: %+v", state)
	}
	sendMemberFrame(t, wrapper, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("\r")})
	for {
		frame, err := wrapper.receive()
		if err != nil {
			t.Fatal(err)
		}
		if frame.Tag == ptyprotocol.ServerExited {
			if frame.Exit != (ptyprotocol.Exit{Kind: ptyprotocol.ExitCode, Value: 3}) {
				t.Fatalf("launcher exit: %+v", frame.Exit)
			}
			break
		}
		if frame.Tag != ptyprotocol.ServerOutput {
			t.Fatalf("unexpected frame while waiting for exit: %+v", frame)
		}
	}
	for _, tag := range []ptyprotocol.ControlKind{ptyprotocol.ControlWaitLauncher, ptyprotocol.ControlAwaitLaunch} {
		reply := memberControl(t, wrapper, ptyprotocol.Control{Tag: tag})
		if reply.Tag != ptyprotocol.ReplyError || reply.Text != "the program has ended" {
			t.Fatalf("post-exit launch wait: %+v", reply)
		}
	}
}

func readMemberLaunchReply(t *testing.T, client *TerminalConnection) ptyprotocol.ControlReply {
	t.Helper()
	frame, err := client.receive()
	if err != nil || frame.Tag != ptyprotocol.ServerControl || frame.Control == nil {
		t.Fatalf("launch control frame: %+v, %v", frame, err)
	}
	return *frame.Control
}

func launchControlFixture(t *testing.T) (*net.UnixAddr, uint32) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	t.Cleanup(cancel)
	size := ptyprotocol.Size{Cols: 80, Rows: 24}
	member, err := startMemberProcess(ctx, shortMemberRoot(t), "launch", size, ports.ProcessSpec{
		Path: "/bin/sh", Args: []string{"-c", "read line; exit 3"},
	})
	if err != nil {
		t.Fatal(err)
	}
	address := member.socket.listener.Addr().(*net.UnixAddr)
	done := make(chan error, 1)
	go func() { done <- member.serve(ctx, size) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("member service did not stop")
		}
	})
	return address, uint32(member.child.Process.Pid)
}
