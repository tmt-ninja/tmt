//go:build darwin || linux

package pty

import (
	"bytes"
	"context"
	"errors"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const memberClientLimit = 16
const memberInputHighWater = 64 * 1024
const memberOutputHighWater = 256 * 1024

type memberClient struct {
	peer    *memberPeer
	out     chan memberWrite
	queue   []memberWrite
	backlog int
	writing bool
	resized bool
	size    ptyprotocol.Size
}

type memberWrite struct {
	data  []byte
	final bool
}

type memberProgress struct {
	client *memberClient
	bytes  int
}

type memberRequest struct {
	client  *memberClient
	message ptyprotocol.ClientMessage
}

type memberService struct {
	member  *memberProcess
	state   memberState
	size    ptyprotocol.Size
	active  *memberClient
	clients map[*memberClient]struct{}
}

func (m *memberProcess) serve(ctx context.Context, size ptyprotocol.Size) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	requests := make(chan memberRequest)
	joined := make(chan *memberClient)
	left := make(chan *memberClient)
	progress := make(chan memberProgress)
	acceptErr := make(chan error, 1)
	output := make(chan ptyprotocol.ServerMessage)
	outputErr := make(chan error, 1)
	input := make(chan []byte)
	var workers sync.WaitGroup
	workers.Go(func() {
		m.acceptClients(ctx, &workers, joined, left, requests, progress, acceptErr)
	})
	workers.Go(func() {
		outputErr <- m.streamOutput(ctx, func(frame ptyprotocol.ServerMessage) error {
			frame.Data = bytes.Clone(frame.Data)
			select {
			case output <- frame:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	})
	workers.Go(func() {
		for {
			select {
			case data := <-input:
				_, _ = m.master.Write(data)
			case <-ctx.Done():
				return
			}
		}
	})
	defer func() {
		cancel()
		_ = m.socket.listener.Close()
		// Closing the master wakes its writer as well as its reader.
		err = errors.Join(err, m.close())
		workers.Wait()
	}()

	service := memberService{
		member:  m,
		state:   memberState{panePID: uint32(m.child.Process.Pid)},
		size:    size,
		clients: make(map[*memberClient]struct{}, memberClientLimit),
	}
	var pending []byte
	for {
		var flush chan []byte
		if len(pending) > 0 {
			flush = input
		}
		liveOutput := output
		if service.congested() {
			liveOutput = nil
		}
		read := requests
		if len(pending) >= memberInputHighWater {
			read = nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-acceptErr:
			return err
		case err := <-outputErr:
			if err != nil {
				return err
			}
		case frame := <-liveOutput:
			if frame.Tag == ptyprotocol.ServerExited {
				service.state.ended = &frame.Exit
				pending = nil
				_ = m.master.SetWriteDeadline(time.Now())
			}
			service.broadcast(frame)
		case client := <-joined:
			service.clients[client] = struct{}{}
			service.queue(client, ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerWelcome, Version: ptyprotocol.Version, Size: service.size})
		case wrote := <-progress:
			wrote.client.backlog -= wrote.bytes
			wrote.client.writing = false
			wrote.client.flush()
		case client := <-left:
			delete(service.clients, client)
			if service.active == client {
				service.active = nil
			}
		case request := <-read:
			service.handle(request, &pending)
		case flush <- pending:
			pending = nil
		}
	}
}

func (m *memberProcess) acceptClients(ctx context.Context, workers *sync.WaitGroup, joined, left chan<- *memberClient, requests chan<- memberRequest, progress chan<- memberProgress, failed chan<- error) {
	// Native reserves at most twice the live limit including refused clients.
	connections := make(chan struct{}, 2*memberClientLimit)
	live := make(chan struct{}, memberClientLimit)
	for {
		socket, err := m.socket.listener.AcceptUnix()
		if err != nil {
			if ctx.Err() == nil {
				failed <- err
			}
			return
		}
		select {
		case connections <- struct{}{}:
		default:
			_ = socket.Close()
			continue
		}
		accepted := time.Now()
		full := false
		select {
		case live <- struct{}{}:
		default:
			full = true
		}
		workers.Go(func() {
			defer func() { <-connections }()
			if !full {
				defer func() { <-live }()
			}
			defer socket.Close()
			stop := context.AfterFunc(ctx, func() { _ = socket.Close() })
			defer stop()
			peer, err := newMemberPeer(socket, accepted, full)
			if err != nil || peer == nil {
				return
			}
			client := &memberClient{peer: peer, out: make(chan memberWrite, 1)}
			select {
			case joined <- client:
			case <-ctx.Done():
				return
			}
			writerDone := make(chan struct{})
			closeWriter := make(chan struct{})
			go func() {
				defer close(writerDone)
				defer socket.Close()
				for {
					select {
					case frame := <-client.out:
						if peer.sendFrame(frame.data) != nil || frame.final {
							return
						}
						select {
						case progress <- memberProgress{client: client, bytes: len(frame.data)}:
						case <-closeWriter:
							return
						case <-ctx.Done():
							return
						}
					case <-closeWriter:
						return
					}
				}
			}()
		readPeer:
			for {
				message, err := peer.receive()
				if err != nil || message.Tag == ptyprotocol.ClientHello || message.Tag == ptyprotocol.ClientDetach {
					break
				}
				select {
				case requests <- memberRequest{client: client, message: message}:
				case <-writerDone:
					break readPeer
				case <-ctx.Done():
					break readPeer
				}
			}
			_ = socket.Close()
			close(closeWriter)
			<-writerDone
			select {
			case left <- client:
			case <-ctx.Done():
			}
		})
	}
}

func (c *memberClient) flush() {
	if c.writing || len(c.queue) == 0 {
		return
	}
	frame := c.queue[0]
	c.queue[0] = memberWrite{}
	c.queue = c.queue[1:]
	c.writing = true
	c.out <- frame
}

func (s *memberService) congested() bool {
	for client := range s.clients {
		if client.backlog >= memberOutputHighWater {
			return true
		}
	}
	return false
}

func (s *memberService) queue(client *memberClient, frame ptyprotocol.ServerMessage) {
	data := frame.Encode()
	// Output is backpressured at the native water mark. A client that keeps
	// sending requests without reading cannot grow its own reply backlog.
	if client.backlog+len(data) > memberOutputHighWater+ptyprotocol.MaxPayload {
		_ = client.peer.socket.Close()
		return
	}
	client.queue = append(client.queue, memberWrite{data: data})
	client.backlog += len(data)
	client.flush()
}

func (s *memberService) broadcast(frame ptyprotocol.ServerMessage) {
	for client := range s.clients {
		s.queue(client, frame)
	}
}

func (s *memberService) resize(size ptyprotocol.Size) {
	if s.size != size {
		_ = sys.ResizePTY(s.member.master, size.Cols, size.Rows)
		s.size = size
		s.broadcast(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerResized, Size: size})
	}
}

func (s *memberService) handle(request memberRequest, pending *[]byte) {
	client, message := request.client, request.message
	if _, live := s.clients[client]; !live {
		return
	}
	switch message.Tag {
	case ptyprotocol.ClientControl:
		reply, handled := s.state.bindingControl(*message.Control)
		if !handled {
			// NOT PORTED (#6938) GO2-15: Remaining launch and terminal controls.
			reply = ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyError, Text: "terminal control unavailable"}
		}
		s.queue(client, ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerControl, Control: &reply})
	case ptyprotocol.ClientResize:
		client.resized, client.size, s.active = true, message.Size, client
		s.resize(message.Size)
	case ptyprotocol.ClientInput:
		if s.state.ended == nil {
			s.state.lastKey = time.Now()
			if s.active != client && client.resized {
				s.active = client
				s.resize(client.size)
			}
			*pending = append(*pending, message.Data...)
		}
	case ptyprotocol.ClientTakeSole:
		for other := range s.clients {
			if other != client {
				delete(s.clients, other)
				if s.active == other {
					s.active = nil
				}
				// Keep only the write already in flight, then report eviction.
				frame := ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerEvicted, Eviction: ptyprotocol.EvictionTakenOver}
				other.queue = []memberWrite{{data: frame.Encode(), final: true}}
				other.flush()
			}
		}
		if client.resized {
			s.active = client
			s.resize(client.size)
		}
	// NOT PORTED (#6938) GO2-19: Snapshot requires the native screen emulator.
	case ptyprotocol.ClientSnapshot:
		_ = client.peer.socket.Close()
	}
}
