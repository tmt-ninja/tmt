//go:build darwin || linux

package pty

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// Maps native every_attached_client_sees_the_output_and_the_exit and
// a_control_answer_after_an_unread_exit_on_the_same_connection_is_still_the_answer.
func TestMemberServiceSerializesBindingAndTerminalFrames(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	size := ptyprotocol.Size{Cols: 80, Rows: 24}
	member, err := startMemberProcess(ctx, shortMemberRoot(t), "live", size, ports.ProcessSpec{
		Path: "/bin/sh", Args: []string{"-c", "read line; stty size; printf 'result:%s\n' \"$line\"; exit 7"},
	})
	if err != nil {
		t.Fatal(err)
	}
	address := member.socket.listener.Addr().(*net.UnixAddr)
	served := make(chan error, 1)
	go func() { served <- member.serve(ctx, size) }()
	defer func() {
		cancel()
		select {
		case err := <-served:
			if !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("member service did not stop")
		}
	}()
	first := connectMemberService(t, address)
	second := connectMemberService(t, address)
	pid := uint32(member.child.pid)
	inspect := ptyprotocol.Control{Tag: ptyprotocol.ControlInspect}
	state := memberControl(t, first, inspect)
	if state.PanePID != pid || state.SupervisorPID != uint32(os.Getpid()) || state.Marker != nil {
		t.Fatalf("initial inspect: %+v", state)
	}
	publish := ptyprotocol.Control{Tag: ptyprotocol.ControlPublishIf, PanePID: pid, Key: "first", Marker: "original"}
	if !memberControl(t, first, publish).Applied {
		t.Fatal("missing marker was not published")
	}
	publish.Key, publish.Marker = "second", "replacement"
	if memberControl(t, second, publish).Applied {
		t.Fatal("replacement without expected key was accepted")
	}
	expectedKey := "first"
	publish.ExpectedKey = &expectedKey
	if !memberControl(t, second, publish).Applied {
		t.Fatal("exact replacement refused")
	}
	if memberControl(t, first, ptyprotocol.Control{Tag: ptyprotocol.ControlClear, Key: "first"}).Applied {
		t.Fatal("stale clear was accepted")
	}
	newSize := ptyprotocol.Size{Cols: 91, Rows: 21}
	sendMemberFrame(t, first, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientResize, Size: newSize})
	for _, client := range []*TerminalConnection{first, second} {
		frame, err := client.receive()
		if err != nil || frame.Tag != ptyprotocol.ServerResized || frame.Size != newSize {
			t.Fatalf("resize: %+v, %v", frame, err)
		}
	}
	sendMemberFrame(t, second, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("ready\r")})
	for _, client := range []*TerminalConnection{first, second} {
		var output bytes.Buffer
		for {
			frame, err := client.receive()
			if err != nil {
				t.Fatal(err)
			}
			if frame.Tag == ptyprotocol.ServerExited {
				if frame.Exit != (ptyprotocol.Exit{Kind: ptyprotocol.ExitCode, Value: 7}) ||
					!bytes.HasSuffix(output.Bytes(), []byte("21 91\r\nresult:ready\r\n")) {
					t.Fatalf("exit %+v after %q", frame.Exit, output.String())
				}
				break
			}
			if frame.Tag != ptyprotocol.ServerOutput {
				t.Fatalf("unexpected frame: %+v", frame)
			}
			output.Write(frame.Data)
		}
	}
	late := connectMemberService(t, address)
	state = memberControl(t, late, inspect)
	if state.PanePID != pid || state.Marker == nil || *state.Marker != "replacement" || state.Ended == nil || state.Ended.Value != 7 {
		t.Fatalf("kept inspect: %+v", state)
	}
	if !memberControl(t, late, ptyprotocol.Control{Tag: ptyprotocol.ControlClear, Key: "second"}).Applied ||
		memberControl(t, first, inspect).Marker != nil {
		t.Fatal("exact clear did not reach the other client")
	}
	sendMemberFrame(t, late, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientTakeSole})
	for _, client := range []*TerminalConnection{first, second} {
		frame, err := client.receive()
		if err != nil || frame.Tag != ptyprotocol.ServerEvicted || frame.Eviction != ptyprotocol.EvictionTakenOver {
			t.Fatalf("take sole: %+v, %v", frame, err)
		}
	}
	if state := memberControl(t, late, inspect); state.Ended == nil || state.Marker != nil {
		t.Fatalf("owner lost control after take sole: %+v", state)
	}

}

func connectMemberService(t *testing.T, address *net.UnixAddr) *TerminalConnection {
	t.Helper()
	socket, err := net.DialUnix("unix", nil, address)
	if err != nil {
		t.Fatal(err)
	}
	client := &TerminalConnection{socket: socket, decoder: ptyprotocol.NewDecoder()}
	t.Cleanup(func() { _ = client.Close() })
	if err := socket.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientHello, Version: ptyprotocol.Version})
	frame, err := client.receive()
	if err != nil || frame.Tag != ptyprotocol.ServerWelcome || frame.Version != ptyprotocol.Version {
		t.Fatalf("member welcome: %+v, %v", frame, err)
	}
	return client
}

func memberControl(t *testing.T, client *TerminalConnection, control ptyprotocol.Control) ptyprotocol.ControlReply {
	t.Helper()
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientControl, Control: &control})
	// Every connected client views the terminal: output, a resize or the
	// exit may be queued to it before the reply. The supervisor promises a
	// reply to a control, not silence before it, so the reply is read as
	// production's TerminalConnection.control and native's client do
	// (pty/client.rs control :184-190): past those frames. A frame this
	// skips was a failure of this helper before, never a pass.
	for {
		frame, err := client.receive()
		if err == nil {
			switch frame.Tag {
			case ptyprotocol.ServerOutput, ptyprotocol.ServerResized, ptyprotocol.ServerExited:
				continue
			}
		}
		if err != nil || frame.Tag != ptyprotocol.ServerControl || frame.Control == nil {
			t.Fatalf("member control: %+v, %v", frame, err)
		}
		return *frame.Control
	}
}

func sendMemberFrame(t *testing.T, client *TerminalConnection, frame ptyprotocol.ClientMessage) {
	t.Helper()
	if err := client.send(frame); err != nil {
		t.Fatal(err)
	}
}
