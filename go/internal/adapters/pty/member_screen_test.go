//go:build darwin || linux

package pty

import (
	"bytes"
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

// Native pty/tests.rs rebuilds a snapshot with visible colors and input modes
// and checks that output before and after it reaches the same client in order.
func TestMemberSnapshotAndCaptureUseOrderedNativeScreen(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	size := ptyprotocol.Size{Cols: 12, Rows: 2}
	const ready = "\x1b[?1049h\x1b[1;31mready\x1b[0m\x1b[?2004h"
	member, err := startMemberProcess(ctx, shortMemberRoot(t), "screen", size, ports.ProcessSpec{
		Path: "/bin/sh", Args: []string{"-c", "stty -echo; read first; printf '%s' \"$1\"; read -r second; printf '%s' \"$second\"", "sh", ready},
	})
	if err != nil {
		t.Fatal(err)
	}
	address := member.socket.listener.Addr().(*net.UnixAddr)
	done := make(chan error, 1)
	go func() { done <- member.serve(ctx, size) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("member service did not stop")
		}
	}()
	client := connectMemberService(t, address)
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientInput, Data: []byte("start\r")})
	var live bytes.Buffer
	for !bytes.Contains(live.Bytes(), []byte(ready)) {
		frame, err := client.receive()
		if err != nil || frame.Tag != ptyprotocol.ServerOutput {
			t.Fatalf("live frame: %+v, %v", frame, err)
		}
		live.Write(frame.Data)
	}
	sendMemberFrame(t, client, ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientSnapshot})
	frame, err := client.receive()
	if err != nil || frame.Tag != ptyprotocol.ServerSnapshotStart {
		t.Fatalf("snapshot start: %+v, %v", frame, err)
	}
	var snapshot bytes.Buffer
	for {
		frame, err := client.receive()
		if err != nil {
			t.Fatal(err)
		}
		if frame.Tag == ptyprotocol.ServerSnapshotEnd && frame.Size == size {
			break
		}
		if frame.Tag != ptyprotocol.ServerSnapshotData {
			t.Fatalf("snapshot frame: %+v", frame)
		}
		snapshot.Write(frame.Data)
	}
	// Exact bytes from the pinned vt100 0.16.2 probe plus the native
	// supervisor's alternate-screen prefix.
	const want = "\x1b[?1049h\x1b[?25h\x1b[m\x1b[H\x1b[J\x1b[31;1mready\x1b[m\x1b>\x1b[?1l\x1b[?2004h"
	if snapshot.String() != want {
		t.Fatalf("snapshot = %q, want %q", snapshot.String(), want)
	}
	capture := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlCapture})
	if capture.Tag != ptyprotocol.ReplyScreen || capture.Text != "ready" {
		t.Fatalf("capture: %+v", capture)
	}
	if !memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlPaste, Data: []byte("response")}).Applied ||
		!memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlEnter}).Applied {
		t.Fatal("live paste and enter refused")
	}
	live.Reset()
	for {
		frame, err := client.receive()
		if err != nil {
			t.Fatal(err)
		}
		if frame.Tag == ptyprotocol.ServerExited {
			break
		}
		if frame.Tag != ptyprotocol.ServerOutput {
			t.Fatalf("unexpected post-snapshot frame: %+v", frame)
		}
		live.Write(frame.Data)
	}
	if live.String() != "\x1b[200~response\x1b[201~" {
		t.Fatalf("terminal received %q", live.String())
	}
}
