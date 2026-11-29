//go:build darwin || linux

package pty

import (
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func (s *memberService) control(request ptyprotocol.Control, pending *[]byte) ptyprotocol.ControlReply {
	terminal := s.member.terminal
	if terminal != nil {
		switch request.Tag {
		case ptyprotocol.ControlPublish, ptyprotocol.ControlPublishIf, ptyprotocol.ControlRelaunch:
			return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyError, Text: "an extra terminal has no binding"}
		case ptyprotocol.ControlTerminal, ptyprotocol.ControlTerminalDetail:
			return s.terminalDetails(request.Tag == ptyprotocol.ControlTerminalDetail)
		}
	}
	if reply, handled := s.state.bindingControl(request); handled {
		if request.Tag == ptyprotocol.ControlInspect {
			reply.Paused = s.paused()
		}
		return reply
	}
	switch request.Tag {
	case ptyprotocol.ControlCapabilities:
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyCapabilities, CapClose: true, CapResume: true,
			CapRelaunch: terminal == nil, CapTerminal: terminal != nil, CapTermDetail: terminal != nil, CapTermRun: terminal != nil}
	case ptyprotocol.ControlTerminal, ptyprotocol.ControlTerminalDetail:
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyError, Text: "this supervisor serves a member, not a terminal"}
	case ptyprotocol.ControlTerminalRun:
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyTerminalRan, TerminalRan: s.runTerminal(request, pending)}
	case ptyprotocol.ControlResume:
		return s.resume()
	case ptyprotocol.ControlRelaunch:
		return s.relaunch(request.RelaunchKind, request.Program)
	case ptyprotocol.ControlClose:
		s.closing = true
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyApplied, Applied: true}
	case ptyprotocol.ControlCapture:
		text := s.screen.Screen().Contents()
		if len(text) > ptyprotocol.MaxPayload {
			return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyError, Text: "the visible screen exceeds the capture byte bound"}
		}
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyScreen, Text: text}
	case ptyprotocol.ControlPaste, ptyprotocol.ControlEnter:
		if s.state.ended != nil {
			return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyError, Text: "the program has ended"}
		}
		if request.Tag == ptyprotocol.ControlEnter {
			*pending = append(*pending, '\r')
		} else if s.screen.Screen().Modes().BracketedPaste {
			*pending = append(*pending, "\x1b[200~"...)
			*pending = append(*pending, request.Data...)
			*pending = append(*pending, "\x1b[201~"...)
		} else {
			*pending = append(*pending, request.Data...)
		}
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyApplied, Applied: true}
	default:
		// NOT PORTED (#6938) GO2-15: Remaining launch and terminal controls.
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyError, Text: "terminal control unavailable"}
	}
}

func (s *memberService) evict(client *memberClient, reason ptyprotocol.Eviction) {
	client.releaseLive()
	delete(s.clients, client)
	if s.active == client {
		s.active = nil
	}
	// Keep only the write already in flight, then report eviction.
	frame := ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerEvicted, Eviction: reason}
	client.queue = []memberWrite{{data: frame.Encode(), final: true}}
	client.flush()
}

func (s *memberService) snapshot(client *memberClient) {
	if client.backlog >= memberOutputHighWater {
		s.evict(client, ptyprotocol.EvictionTooSlow)
		return
	}
	screen := s.screen.Screen()
	state := screen.StateFormatted()
	if screen.Modes().AlternateScreen {
		state = append([]byte("\x1b[?1049h"), state...)
	}
	queue := func(frame ptyprotocol.ServerMessage) {
		client.enqueue(frame.Encode())
	}
	// A snapshot may itself exceed the backlog mark. Queue it as one ordered
	// operation and let the regular output backpressure wait for the reader.
	queue(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerSnapshotStart})
	for chunk := range slices.Chunk(state, ptyprotocol.MaxOutput) {
		queue(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerSnapshotData, Data: chunk})
	}
	queue(ptyprotocol.ServerMessage{Tag: ptyprotocol.ServerSnapshotEnd, Size: s.size})
}
