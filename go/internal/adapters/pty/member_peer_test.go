//go:build darwin || linux

package pty

import (
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func TestMemberPeerHandshakePreservesPipelinedControl(t *testing.T) {
	server, client := memberPeerFixture(t)
	size := ptyprotocol.Size{Cols: 61, Rows: 23}
	hello := ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientHello, Version: ptyprotocol.Version}
	inspect := ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientControl, Control: &ptyprotocol.Control{Tag: ptyprotocol.ControlInspect}}
	if _, err := client.socket.Write(append(hello.Encode(), inspect.Encode()...)); err != nil {
		t.Fatal(err)
	}
	peer, err := newMemberPeer(server, time.Now(), false)
	if err != nil || peer == nil {
		t.Fatalf("accept: %v, %v", peer, err)
	}
	if err := peer.send(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerWelcome, Version: ptyprotocol.Version, Size: size}); err != nil {
		t.Fatal(err)
	}
	welcome, err := client.receive()
	if err != nil || welcome.Tag != ptyprotocol.ServerWelcome || welcome.Version != ptyprotocol.Version || welcome.Size != size {
		t.Fatalf("welcome: %+v, %v", welcome, err)
	}
	message, err := peer.receive()
	if err != nil || message.Tag != ptyprotocol.ClientControl || message.Control == nil || message.Control.Tag != ptyprotocol.ControlInspect {
		t.Fatalf("pipelined inspect: %+v, %v", message, err)
	}
}

func TestMemberPeerRefusesInvalidHandshake(t *testing.T) {
	hello := ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientHello, Version: ptyprotocol.Version}
	for _, test := range []struct {
		name   string
		first  []byte
		age    time.Duration
		full   bool
		reason ptyprotocol.Refusal
	}{
		{name: "snapshot first", first: (ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientSnapshot}).Encode(), reason: ptyprotocol.RefusalHandshake},
		{name: "wrong version", first: (ptyprotocol.ClientMessage{Tag: ptyprotocol.ClientHello, Version: ptyprotocol.Version + 1}).Encode(), reason: ptyprotocol.RefusalVersion},
		{name: "silence", age: memberHelloBudget + time.Second, reason: ptyprotocol.RefusalHandshake},
		{name: "full", first: hello.Encode(), full: true, reason: ptyprotocol.RefusalFull},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, client := memberPeerFixture(t)
			if len(test.first) > 0 {
				if _, err := client.socket.Write(test.first); err != nil {
					t.Fatal(err)
				}
			}
			peer, err := newMemberPeer(server, time.Now().Add(-test.age), test.full)
			if peer != nil || err != nil {
				t.Fatalf("accept: %v, %v", peer, err)
			}
			refusal, err := client.receive()
			if err != nil || refusal.Tag != ptyprotocol.ServerRefused || refusal.Refusal != test.reason {
				t.Fatalf("refusal: %+v, %v", refusal, err)
			}
			if err := server.CloseWrite(); err != nil {
				t.Fatal(err)
			}
			if _, err := client.receive(); !errors.Is(err, io.EOF) {
				t.Fatalf("unexpected frame after refusal: %v", err)
			}
		})
	}
}

func memberPeerFixture(t *testing.T) (*net.UnixConn, *TerminalConnection) {
	t.Helper()
	socket, err := openMemberSocket(shortMemberRoot(t), "wire")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := socket.close(); err != nil {
			t.Error(err)
		}
	})
	peer, err := net.DialUnix("unix", nil, socket.listener.Addr().(*net.UnixAddr))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = peer.Close() })
	deadline := time.Now().Add(2 * time.Second)
	if err := socket.listener.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	if err := peer.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	server, err := socket.listener.AcceptUnix()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	return server, &TerminalConnection{socket: peer, decoder: ptyprotocol.NewDecoder()}
}
