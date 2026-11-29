//go:build darwin || linux

package pty

import (
	"io"
	"net"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const (
	memberHelloBudget = 5 * time.Second
	memberWriteBudget = 3 * time.Second
)

// memberPeer keeps one decoder across Hello and subsequent frames. Clients
// can pipeline Hello and their first request in a single socket write.
type memberPeer struct {
	socket  *net.UnixConn
	decoder *ptyprotocol.Decoder
}

func acceptMemberPeer(socket *net.UnixConn, accepted time.Time, size ptyprotocol.Size, full bool) (*memberPeer, error) {
	peer := &memberPeer{socket: socket, decoder: ptyprotocol.NewDecoder()}
	refuse := func(reason ptyprotocol.Refusal) (*memberPeer, error) {
		return nil, peer.send(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerRefused, Refusal: reason})
	}
	uid, _, err := sys.UnixPeer(socket)
	if err != nil || uid != uint32(os.Geteuid()) {
		return refuse(ptyprotocol.RefusalOwner)
	}
	if full {
		return refuse(ptyprotocol.RefusalFull)
	}
	if err := socket.SetReadDeadline(accepted.Add(memberHelloBudget)); err != nil {
		return nil, err
	}
	hello, err := peer.receive()
	if err != nil {
		if deadline, ok := err.(net.Error); ok && deadline.Timeout() {
			return refuse(ptyprotocol.RefusalHandshake)
		}
		return nil, err
	}
	if hello.Tag != ptyprotocol.ClientHello {
		return refuse(ptyprotocol.RefusalHandshake)
	}
	if hello.Version != ptyprotocol.Version {
		return refuse(ptyprotocol.RefusalVersion)
	}
	if err := peer.send(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerWelcome, Version: ptyprotocol.Version, Size: size}); err != nil {
		return nil, err
	}
	if err := socket.SetReadDeadline(time.Time{}); err != nil {
		return nil, err
	}
	return peer, nil
}

func (p *memberPeer) receive() (ptyprotocol.ClientMessage, error) {
	var buffer [8192]byte
	for {
		frame, ready, err := p.decoder.NextClient()
		if ready || err != nil {
			return frame, err
		}
		n, err := p.socket.Read(buffer[:])
		if n == 0 {
			return ptyprotocol.ClientMessage{}, err
		}
		if err := p.decoder.Push(buffer[:n]); err != nil {
			return ptyprotocol.ClientMessage{}, err
		}
	}
}

// send is called by the connection's single writer.
func (p *memberPeer) send(message ptyprotocol.ServerMessage) error {
	if err := p.socket.SetWriteDeadline(time.Now().Add(memberWriteBudget)); err != nil {
		return err
	}
	data := message.Encode()
	n, err := p.socket.Write(data)
	if err == nil && n != len(data) {
		return io.ErrShortWrite
	}
	return err
}
