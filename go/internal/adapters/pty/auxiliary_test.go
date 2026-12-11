//go:build darwin || linux

package pty

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestListAuxiliarySharesOneDeadlineAcrossUnresponsiveSockets(t *testing.T) {
	root := shortMemberRoot(t)
	dir, err := openMemberDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	// Three privately owned listeners accept connections in the kernel but
	// never answer Hello. Waiting one budget per socket would take 1.5 s.
	for i := range 3 {
		socket := filepath.Join(root.Dir, "pty", fmt.Sprintf("term_%032x.sock", i+1))
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: socket})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		if err := os.Chmod(socket, 0600); err != nil {
			t.Fatal(err)
		}
	}
	const owner = core.IdentityID("c6fe6ab1-dd9a-4f4c-8910-f8a03277413a")
	start := time.Now()
	list := ListAuxiliary(t.Context(), root, []core.IdentityID{owner})
	if elapsed := time.Since(start); elapsed < auxiliaryListBudget || elapsed >= 2*auxiliaryListBudget {
		t.Fatalf("shared deadline not used: %s", elapsed)
	}
	if list[owner] == nil || len(list[owner]) != 0 {
		t.Fatalf("unresponsive sockets changed roster: %+v", list)
	}
}

func TestCloseOwnedAuxiliariesReportsStalledPeersInOrder(t *testing.T) {
	root := shortMemberRoot(t)
	dir, err := openMemberDirectory(root)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	const owner = core.IdentityID("c6fe6ab1-dd9a-4f4c-8910-f8a03277413a")
	want := []string{"term_00000000000000000000000000000001", "term_00000000000000000000000000000002"}
	results := make(chan error, len(want))
	for _, id := range slices.Backward(want) {
		path := auxiliarySocket(root, id)
		listener, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = listener.Close() })
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}
		deadline := time.Now().Add(4 * time.Second)
		if err := listener.SetDeadline(deadline); err != nil {
			t.Fatal(err)
		}
		go func() { results <- stalledAuxiliaryPeer(listener, owner, deadline) }()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 1200*time.Millisecond)
	defer cancel()
	deadline, _ := ctx.Deadline()
	left := CloseOwnedAuxiliaries(ctx, root, owner)
	// Socket I/O may reach the absolute deadline before the context's timer callback runs.
	if !slices.Equal(left, want) || time.Now().Before(deadline) {
		t.Fatalf("stalled sockets: %v, time past deadline: %s", left, time.Since(deadline))
	}
	for range want {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
}

func stalledAuxiliaryPeer(listener *net.UnixListener, owner core.IdentityID, deadline time.Time) error {
	socket, err := listener.AcceptUnix()
	if err != nil {
		return err
	}
	defer socket.Close()
	peer, err := newMemberPeer(socket, time.Now(), false)
	if err != nil || peer == nil {
		return errors.Join(err, errors.New("fixture supervisor refused the client"))
	}
	if err := socket.SetReadDeadline(deadline); err != nil {
		return err
	}
	if err := peer.send(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerWelcome,
		Version: ptyprotocol.Version, Size: ptyprotocol.Size{Cols: 80, Rows: 24}}); err != nil {
		return err
	}
	for _, exchange := range []struct {
		request ptyprotocol.ControlKind
		reply   ptyprotocol.ControlReply
	}{
		{ptyprotocol.ControlCapabilities, ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyCapabilities, CapTerminal: true}},
		{ptyprotocol.ControlTerminal, ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyTerminal, Owner: string(owner), Busy: true}},
		{ptyprotocol.ControlClose, ptyprotocol.ControlReply{}},
	} {
		frame, err := peer.receive()
		if err != nil {
			return err
		}
		if frame.Control == nil || frame.Control.Tag != exchange.request {
			return fmt.Errorf("received %+v, want control %v", frame, exchange.request)
		}
		if exchange.request != ptyprotocol.ControlClose {
			if err := peer.send(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerControl, Control: &exchange.reply}); err != nil {
				return err
			}
		}
	}
	_, err = peer.receive()
	if !errors.Is(err, io.EOF) {
		return fmt.Errorf("wanted disconnect after one unanswered close, got %v", err)
	}
	return nil
}
