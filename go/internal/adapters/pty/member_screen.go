//go:build darwin || linux

package pty

import (
	"context"
	"math"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// stopKeyObservation is native supervisor.rs STOP_KEY_OBSERVATION: the most
// a stop key waits to prove its process while the serve loop waits.
const stopKeyObservation = 500 * time.Millisecond

func (s *memberService) control(request ptyprotocol.Control, pending *[]byte) ptyprotocol.ControlReply {
	terminal := s.member.terminal
	if terminal != nil {
		switch request.Tag {
		case ptyprotocol.ControlPublish, ptyprotocol.ControlPublishIf, ptyprotocol.ControlRelaunch:
			return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyError, Text: "an extra terminal has no binding"}
		case ptyprotocol.ControlTerminal, ptyprotocol.ControlTerminalDetail, ptyprotocol.ControlTerminalNamedDetail:
			return s.terminalDetails(request.Tag != ptyprotocol.ControlTerminal, request.Tag == ptyprotocol.ControlTerminalNamedDetail)
		}
	}
	if s.shellPublication(request) {
		s.state.panePID, s.state.key, s.state.marker = request.PanePID, request.Key, request.Marker
		s.state.shell = false
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyApplied, Applied: true}
	}
	if reply, handled := s.state.bindingControl(request); handled {
		if request.Tag == ptyprotocol.ControlInspect {
			reply.Paused = s.paused()
			reply.Headless = terminal == nil && s.state.ended == nil && s.member.child.headless
		}
		return reply
	}
	switch request.Tag {
	case ptyprotocol.ControlCapabilities:
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyCapabilities, CapClose: true, CapResume: true,
			CapRelaunch: terminal == nil, CapTerminal: terminal != nil, CapTermDetail: terminal != nil, CapTermRun: terminal != nil,
			CapTermRename: terminal.memberTerminal(), CapTermScript: terminal != nil && terminal.posixShell()}
	case ptyprotocol.ControlTerminal, ptyprotocol.ControlTerminalDetail, ptyprotocol.ControlTerminalNamedDetail:
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyError, Text: "this supervisor serves a member, not a terminal"}
	case ptyprotocol.ControlTerminalRename:
		// Native supervisor.rs: only a live member's extra terminal takes a
		// name; a saved shell or an ending terminal answers false.
		live := terminal.memberTerminal() && s.state.ended == nil && !s.closing
		if live {
			terminal.name = request.Name
		}
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyApplied, Applied: live}
	case ptyprotocol.ControlTerminalRun:
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyTerminalRan, TerminalRan: s.runTerminal(request, pending)}
	case ptyprotocol.ControlFeatures:
		var features uint32
		if terminal == nil {
			features = ptyprotocol.FeatureStopKeys | ptyprotocol.FeatureShellProcess | ptyprotocol.FeatureKeepsHeadless
			if s.member.child.headless && s.state.ended == nil {
				features = ptyprotocol.FeatureShellProcess | ptyprotocol.FeatureKeepsHeadless | ptyprotocol.FeatureHeadless
			} else if s.state.ended == nil && time.Since(s.member.child.started) < agentStartingLimit && sys.TakesLines(s.member.master) {
				features |= ptyprotocol.FeatureStarting
			}
		}
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyFeatures, Features: features}
	case ptyprotocol.ControlShellProcess:
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyShellProcess, PanePID: s.shellProcess()}
	case ptyprotocol.ControlStopKey:
		if terminal != nil {
			return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyError, Text: "this supervisor serves a terminal, not a member"}
		}
		return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyStopKeyed, StopKeyed: s.stopKey(request, pending)}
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
		if s.member.child.headless {
			return ptyprotocol.ControlReply{Tag: ptyprotocol.ReplyError, Text: headlessInputRefused}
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
		// A control this supervisor does not serve.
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

// stopKey is native supervisor.rs stop_key (#7252): one key of the agent's
// own quit, typed only while the exact process leads the terminal's
// foreground group. Anything uncertain refuses with nothing typed.
func (s *memberService) stopKey(request ptyprotocol.Control, pending *[]byte) ptyprotocol.StopKeyResult {
	if s.member.child.headless {
		return ptyprotocol.StopKeyNotForeground
	}
	if s.state.ended != nil || s.closing || s.paused() || len(*pending) > 0 || s.inputInFlight {
		return ptyprotocol.StopKeyBusy
	}
	if request.MemberPID > math.MaxInt32 {
		return ptyprotocol.StopKeyReplaced
	}
	pid := int(request.MemberPID)
	expected := runtime.Incarnation{PID: pid, Start: request.MemberStart}
	ctx, cancel := context.WithTimeout(s.ctx, stopKeyObservation)
	seen, err := runtime.Observer{Process: process.Runner{}}.Observe(ctx, pid)
	cancel()
	if !expected.Valid() || err != nil || seen.Match(expected) != runtime.Alive {
		return ptyprotocol.StopKeyReplaced
	}
	if !sys.PTYLeadsForeground(s.member.master, pid) {
		return ptyprotocol.StopKeyNotForeground
	}
	// Typed, never pasted: the agent must read a slash command as typed input.
	switch request.StopKey {
	case ptyprotocol.StopKeyEscape:
		*pending = append(*pending, 0x1b)
	case ptyprotocol.StopKeyEnter:
		*pending = append(*pending, '\r')
	case ptyprotocol.StopKeyCommand:
		*pending = append(*pending, request.Command...)
	}
	return ptyprotocol.StopKeyTyped
}
