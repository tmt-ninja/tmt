//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestMemberCloseRepliesBeforeRemovingSocketAndLock(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	root := shortMemberRoot(t)
	size := ptyprotocol.Size{Cols: 80, Rows: 24}
	const id = "close"
	member, err := startMemberProcess(ctx, root, id, size, ports.ProcessSpec{
		Path: "/bin/sh", Args: []string{"-c", "read line; exit 3"},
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
			if err != nil && !errors.Is(err, context.Canceled) {
				t.Error(err)
			}
		case <-time.After(3 * time.Second):
			t.Error("member service did not stop")
		}
	}()
	client := connectMemberService(t, address)
	capabilities := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlCapabilities})
	if capabilities.Tag != ptyprotocol.ReplyCapabilities || !capabilities.CapClose {
		t.Fatalf("member capabilities: %+v", capabilities)
	}
	reply := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlClose})
	if reply.Tag != ptyprotocol.ReplyApplied || !reply.Applied {
		t.Fatalf("member close refused: %+v", reply)
	}
	frame, err := client.receive()
	if err != nil || frame.Tag != ptyprotocol.ServerExited {
		t.Fatalf("member exit after close: %+v, %v", frame, err)
	}
	if _, err := client.receive(); err == nil {
		t.Fatal("closed supervisor kept the client")
	}
	select {
	case err := <-done:
		done <- err // ownership cleanup below verifies the exact result again
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("member did not settle after close")
	}
	for _, suffix := range []string{".sock", ".lock"} {
		path := filepath.Join(root.Dir, "pty", id+suffix)
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("member entry remains: %s", path)
		}
	}
}
