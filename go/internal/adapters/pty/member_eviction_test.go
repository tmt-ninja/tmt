//go:build darwin || linux

package pty

import (
	"bytes"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestStalledPeerCompletesStartedFrameBeforeEviction(t *testing.T) {
	server, client := memberPeerFixture(t)
	if err := server.SetWriteBuffer(1024); err != nil {
		t.Fatal(err)
	}
	peer := &memberPeer{socket: server}
	data := bytes.Repeat([]byte{'x'}, ptyprotocol.MaxOutput)
	frame := (ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerOutput, Data: data}).Encode()
	written, err := peer.writeFrame(frame, 40*time.Millisecond, time.Time{})
	if !errors.Is(err, os.ErrDeadlineExceeded) || written <= 0 || written >= len(frame) {
		t.Fatalf("private socket wrote %d/%d before deadline: %v", written, len(frame), err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		peer.finishStalled(frame, written)
	}()
	first, err := client.receive()
	if err != nil || first.Tag != ptyprotocol.ServerOutput || !bytes.Equal(first.Data, data) {
		t.Errorf("invalid in-flight output frame: %d bytes, %v", len(first.Data), err)
	}
	last, err := client.receive()
	if err != nil || last.Tag != ptyprotocol.ServerEvicted || last.Eviction != ptyprotocol.EvictionTooSlow {
		t.Errorf("stalled client final frame: %+v, %v", last, err)
	}
	<-done
}
