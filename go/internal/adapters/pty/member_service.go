//go:build darwin || linux

package pty

import (
	"bytes"
	"context"
	"errors"
	"os"
	"sync"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/internal/vt100"
)

const memberClientLimit = 16
const memberInputHighWater = 64 * 1024
const memberOutputHighWater = 256 * 1024

type memberClient struct {
	peer         *memberPeer
	out          chan memberWrite
	queue        []memberWrite
	backlog      int
	writing      bool
	resized      bool
	size         ptyprotocol.Size
	waitLauncher bool
	waitLaunch   bool
	releaseLive  func()
}

type memberWrite struct {
	data  []byte
	final bool
}

type memberProgress struct {
	client *memberClient
	bytes  int
}

type memberInput struct {
	child *memberChild
	data  []byte
}

type memberRequest struct {
	client  *memberClient
	message ptyprotocol.ClientMessage
}

type memberService struct {
	ctx               context.Context
	member            *memberProcess
	state             memberState
	size              ptyprotocol.Size
	screen            *vt100.Parser
	active            *memberClient
	clients           map[*memberClient]struct{}
	launcherListening bool
	launchReady       bool
	closing           bool
	inputInFlight     bool
	startOutput       func()
}

func (m *memberProcess) serve(ctx context.Context, size ptyprotocol.Size) error {
	return m.serveWithAdmission(ctx, size, 90*time.Second)
}

func (m *memberProcess) serveWithAdmission(ctx context.Context, size ptyprotocol.Size, admission time.Duration) (err error) {
	ctx, cancel := context.WithCancel(ctx)
	requests := make(chan memberRequest)
	joined := make(chan *memberClient)
	left := make(chan *memberClient)
	progress := make(chan memberProgress)
	acceptErr := make(chan error, 1)
	output := make(chan ptyprotocol.ServerMessage)
	outputErr := make(chan error, 1)
	input := make(chan memberInput)
	inputDelivered := make(chan struct{})
	var workers sync.WaitGroup
	var ownerGone <-chan struct{}
	if m.terminal != nil && m.terminal.owner.Member.PID != 0 {
		gone := make(chan struct{})
		ownerGone = gone
		workers.Go(func() { m.terminal.watchOwner(ctx, gone) })
	}
	workers.Go(func() {
		m.acceptClients(ctx, &workers, joined, left, requests, progress, acceptErr)
	})
	startOutput := func() {
		workers.Go(func() {
			var exit ptyprotocol.ServerMessage
			err := m.streamOutput(ctx, func(frame ptyprotocol.ServerMessage) error {
				if frame.Tag == ptyprotocol.ServerExited {
					exit = frame
					return nil
				}
				frame.Data = bytes.Clone(frame.Data)
				select {
				case output <- frame:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			})
			if err != nil {
				select {
				case outputErr <- err:
				case <-ctx.Done():
				}
				return
			}
			// The old reader and deadline wake have finished before the actor
			// can observe the exit and admit another child on this master.
			select {
			case output <- exit:
			case <-ctx.Done():
			}
		})
	}
	startOutput()
	workers.Go(func() {
		for {
			select {
			case input := <-input:
				m.inputMu.Lock()
				if input.child == m.child {
					select {
					case <-input.child.exited:
					default:
						// The one write into a member's terminal. Whoever asked,
						// also an older client, a headless agent gets none of it.
						if !input.child.headless {
							_, _ = m.master.Write(input.data)
						}
					}
				}
				m.inputMu.Unlock()
				if m.terminal != nil {
					select {
					case inputDelivered <- struct{}{}:
					case <-ctx.Done():
						return
					}
				}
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
		ctx:         ctx,
		member:      m,
		state:       memberState{panePID: uint32(m.child.pid)},
		size:        size,
		screen:      vt100.New(size.Rows, size.Cols),
		clients:     make(map[*memberClient]struct{}, memberClientLimit),
		startOutput: startOutput,
	}
	var pending []byte
	// held keeps the client requests read between the program's reap and the
	// record of its end, answered in order once ended is set.
	var held []memberRequest
	closedTerminal := make(chan error, 1)
	closeTerminal := func() {
		service.closing = true
		pending = nil
		workers.Go(func() { closedTerminal <- m.closeTerminal() })
	}
	var flushDeadline <-chan time.Time
	var flushTimer, admissionTimer *time.Timer
	var admissionDeadline <-chan time.Time
	var admissionHangup bool
	defer func() {
		if flushTimer != nil {
			flushTimer.Stop()
		}
		if admissionTimer != nil {
			admissionTimer.Stop()
		}
	}()
	for {
		if service.state.replaced != nil && admissionTimer == nil && !service.closing {
			admissionTimer = time.NewTimer(admission)
			admissionDeadline = admissionTimer.C
		}
		if admissionTimer != nil && (service.state.replaced == nil || service.closing) {
			admissionTimer.Stop()
			admissionTimer, admissionDeadline, admissionHangup = nil, nil, false
		}
		if flushDeadline != nil && service.state.ended != nil && service.drained() {
			return nil
		}
		if service.state.ended != nil && len(held) > 0 {
			for _, request := range held {
				service.handle(request, &pending)
			}
			held = nil
			if service.closing {
				closeTerminal()
			}
		}
		// Native supervisor run (:525-528) reaps and records the end
		// (ended_with :576-600) before it serves another client: a reaped
		// program's pid is gone, so no answer may still call it running.
		// Between the reap and that record, no client request is served and
		// no client's congestion holds the bounded drain or the Exited frame.
		ending := service.state.ended == nil && m.child.reaped()
		var flush chan memberInput
		if len(pending) > 0 && !service.inputInFlight {
			flush = input
		}
		liveOutput := output
		if !service.closing && service.congested() && !ending {
			liveOutput = nil
		}
		read := requests
		if service.closing || len(pending) >= memberInputHighWater || ending {
			read = nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ownerGone:
			ownerGone = nil
			if !service.closing {
				closeTerminal()
			}
		case <-admissionDeadline:
			if admissionHangup {
				_ = m.child.signal(ctx, sys.PTYKill)
				admissionDeadline = nil
			} else {
				_ = m.child.signal(ctx, sys.PTYHangup)
				_ = m.child.signal(ctx, sys.PTYContinue)
				admissionHangup = true
				admissionTimer.Reset(memberHangupGrace)
			}
		case err := <-closedTerminal:
			if err != nil {
				return err
			}
			// Native gives clients half a second to take the last frames.
			flushTimer = time.NewTimer(500 * time.Millisecond)
			flushDeadline = flushTimer.C
		case <-flushDeadline:
			return nil
		case err := <-acceptErr:
			return err
		case err := <-outputErr:
			if err != nil {
				return err
			}
		case frame := <-liveOutput:
			if frame.Tag == ptyprotocol.ServerOutput {
				if service.closing {
					continue
				}
				service.screen.Feed(frame.Data)
			}
			if frame.Tag == ptyprotocol.ServerExited {
				service.ended(frame.Exit)
				for client := range service.clients {
					client.waitLauncher, client.waitLaunch = false, false
				}
				pending = nil
				_ = m.master.SetWriteDeadline(time.Now())
			}
			service.broadcast(frame)
			if frame.Tag == ptyprotocol.ServerExited && m.terminal != nil && !service.closing {
				closeTerminal()
			}
		case client := <-joined:
			if service.closing {
				_ = client.peer.socket.Close()
				continue
			}
			service.clients[client] = struct{}{}
			service.queue(client, ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerWelcome, Version: ptyprotocol.Version, Size: service.size})
		case wrote := <-progress:
			wrote.client.backlog -= wrote.bytes
			wrote.client.writing = false
			wrote.client.flush()
		case client := <-left:
			client.releaseLive()
			delete(service.clients, client)
			if service.active == client {
				service.active = nil
			}
		case request := <-read:
			if service.state.ended == nil && m.child.reapNow(ctx) {
				held = append(held, request)
				continue
			}
			service.handle(request, &pending)
			if service.closing {
				closeTerminal()
			}
		case flush <- memberInput{child: m.child, data: pending}:
			pending = nil
			service.inputInFlight = m.terminal != nil
		case <-inputDelivered:
			service.inputInFlight = false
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
			var released sync.Once
			release := func() {
				released.Do(func() {
					if !full {
						<-live
					}
				})
			}
			defer release()
			defer socket.Close()
			stop := context.AfterFunc(ctx, func() { _ = socket.Close() })
			defer stop()
			peer, err := newMemberPeer(socket, accepted, full)
			if err != nil || peer == nil {
				return
			}
			client := &memberClient{peer: peer, out: make(chan memberWrite, 1), releaseLive: release}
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
						if frame.final {
							_, _ = peer.writeFrame(frame.data, memberClosingGrace, time.Now().Add(memberClosingGrace))
							return
						}
						written, err := peer.writeFrame(frame.data, memberWriteBudget, time.Time{})
						if err != nil {
							if errors.Is(err, os.ErrDeadlineExceeded) {
								select {
								case left <- client:
									peer.finishStalled(frame.data, written)
								case <-closeWriter:
								case <-ctx.Done():
								}
							}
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

func (s *memberService) drained() bool {
	for client := range s.clients {
		if client.writing || len(client.queue) != 0 {
			return false
		}
	}
	return true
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
		s.evict(client, ptyprotocol.EvictionTooSlow)
		return
	}
	client.enqueue(data)
}

func (c *memberClient) enqueue(data []byte) {
	c.queue = append(c.queue, memberWrite{data: data})
	c.backlog += len(data)
	c.flush()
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
		s.screen.Screen().Resize(size.Rows, size.Cols)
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
		if reply, send := s.launchControl(client, *message.Control, pending); send {
			s.queueControl(client, reply)
		}
	case ptyprotocol.ClientResize:
		client.resized, client.size, s.active = true, message.Size, client
		s.resize(message.Size)
	case ptyprotocol.ClientInput:
		if s.state.ended == nil && !s.member.child.headless {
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
				s.evict(other, ptyprotocol.EvictionTakenOver)
			}
		}
		if client.resized {
			s.active = client
			s.resize(client.size)
		}
	case ptyprotocol.ClientSnapshot:
		s.snapshot(client)
	}
}
