//go:build darwin || linux

package api

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

const (
	opsTerminalStream = "terminal.stream"
	opsTerminalResume = "terminal.resume"
	opsTerminalSilent = "TERMINAL_SILENT"
)

type opsTerminalResource struct {
	IdentityID core.IdentityID  `json:"identityId"`
	Host       string           `json:"host"`
	Socket     string           `json:"socket"`
	Pane       string           `json:"pane"`
	Paused     bool             `json:"paused"`
	Ended      *opsTerminalExit `json:"ended,omitempty"`
	Foreground string           `json:"foreground,omitempty"`
}

type opsTerminalExit struct {
	Code   *int32 `json:"code,omitempty"`
	Signal *int32 `json:"signal,omitempty"`
}

func (s *requestSession) respondOpsTerminalMember(ctx context.Context, request Request) (any, *Fault) {
	var input struct {
		IdentityID core.IdentityID `json:"identityId"`
	}
	if !decodeObject(request.Input, &input) || !validOpsReferenceID(string(input.IdentityID)) {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	identity, binding, err := readOpsIdentityBinding(ctx, s.store, input.IdentityID)
	if err != nil {
		return nil, unavailable()
	}
	if identity == nil {
		return nil, &Fault{Code: "NAME_NOT_FOUND", Message: "The selected identity was not found."}
	}
	if binding == nil {
		return nil, opsTerminalUnavailable()
	}
	if binding.Server.Host != "pty" {
		if request.Operation == opsTerminalResume {
			return nil, &Fault{Code: "TERMINAL_RESUME_UNSUPPORTED", Message: "Only a member on the built-in host can be resumed from here. In its own pane, type fg."}
		}
		return nil, opsTerminalUnavailable()
	}
	if request.Operation == opsTerminalResume {
		err := pty.ResumeTerminal(ctx, s.root, *identity, *binding)
		switch {
		case errors.Is(err, pty.ErrTerminalResumeUnsupported):
			return nil, &Fault{Code: "TERMINAL_RESUME_UNSUPPORTED", Message: "Resume is unsupported by this member's supervisor; restart the member."}
		case err != nil:
			return nil, opsTerminalUnavailable()
		default:
			return struct {
				IdentityID core.IdentityID `json:"identityId"`
				Resumed    bool            `json:"resumed"`
			}{identity.ID, true}, nil
		}
	}
	state, err := pty.ReadTerminalState(ctx, s.root, *identity, *binding)
	if pty.TerminalSilent(err) {
		return nil, &Fault{Code: opsTerminalSilent, Message: "The terminal of " + string(identity.Name) + " does not answer."}
	}
	if err != nil {
		return nil, opsTerminalUnavailable()
	}
	return opsTerminalStreamDocument(*identity, *binding, state), nil
}

func opsTerminalUnavailable() *Fault {
	return &Fault{Code: "TERMINAL_STREAM_UNAVAILABLE", Message: "The identity has no live member on the built-in host."}
}

func opsTerminalStreamDocument(identity core.Identity, binding core.Binding, state pty.TerminalState) opsTerminalResource {
	out := opsTerminalResource{IdentityID: identity.ID, Host: binding.Server.Host,
		Socket: binding.Server.Socket, Pane: binding.PaneID, Paused: state.Paused}
	if state.Ended != nil {
		if state.Ended.Kind == ptyprotocol.ExitSignal {
			out.Ended = &opsTerminalExit{Signal: &state.Ended.Value}
		} else {
			out.Ended = &opsTerminalExit{Code: &state.Ended.Value}
		}
	}
	if state.Shell || state.Ended == nil && agentEndedInShell(binding) {
		out.Foreground = "shell"
	}
	return out
}

// agentEndedInShell: the member's agent ran in a shell of its terminal and has
// ended, so that shell has the terminal again. An agent that its own launcher
// runs takes the terminal's program with it when it ends.
func agentEndedInShell(binding core.Binding) bool {
	session := binding.Session
	return session.RuntimeState == "ended" && session.LaunchOwner != nil && session.LaunchOwner.PID != binding.PanePID
}
