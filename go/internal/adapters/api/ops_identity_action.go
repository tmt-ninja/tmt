package api

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

const (
	opsIdentityStop   = "identity.stop"
	opsIdentityRemove = "identity.remove"
)

type IdentityAction struct {
	ID           core.IdentityID
	ExpectedName string
	Stop         bool
	Close        bool
	// Now sends TERM at once instead of letting the agent quit. Person only.
	Now bool
	// Seen is what a refusal named: the member's shell and the programs in it,
	// which may end now. Person only.
	Seen []string
	// Remove removes the member after the stop, in the same call.
	Remove bool
	// Check only answers which agent a stop would end.
	Check bool
	// Agent is the one that the stop is for; another one is a conflict.
	Agent *IdentityAgent
	// Anyway removes a member whose agent is not proven ended. Person only.
	Anyway *IdentityAnyway
}

// IdentityAgent is the agent that a member has, or had, as a person is asked
// about it.
type IdentityAgent struct {
	BindingID core.BindingID `json:"bindingId"`
	Host      string         `json:"host"`
	Pane      string         `json:"pane"`
	Process   uint64         `json:"process,omitempty"`
	// ProcessStart tells Process from a later one with the same number.
	ProcessStart string `json:"processStart,omitempty"`
}

// Same reports whether two questions are about the same agent.
func (a IdentityAgent) Same(other IdentityAgent) bool {
	return a.BindingID == other.BindingID && a.Process == other.Process && a.ProcessStart == other.ProcessStart
}

// IdentityAnyway names the agent that the person was asked about.
type IdentityAnyway struct {
	BindingID    core.BindingID `json:"bindingId"`
	Process      uint64         `json:"process,omitempty"`
	ProcessStart string         `json:"processStart,omitempty"`
	// Close ends what runs in a built-in member's terminal, with the terminal.
	Close bool `json:"close,omitempty"`
}

type IdentityActionExecution func(context.Context, *storage.Storage, IdentityAction) (any, *Fault)

func (s *requestSession) respondIdentityAction(ctx context.Context, request Request) (any, *Fault) {
	var input struct {
		IdentityID   core.IdentityID `json:"identityId"`
		ExpectedName *string         `json:"expectedName"`
		Anyway       *IdentityAnyway `json:"anyway,omitempty"`
	}
	action := IdentityAction{Stop: request.Operation == opsIdentityStop}
	if action.Stop {
		var stop struct {
			IdentityID   core.IdentityID `json:"identityId"`
			ExpectedName *string         `json:"expectedName"`
			Close        *bool           `json:"close"`
			Now          bool            `json:"now,omitempty"`
			Seen         []string        `json:"seen,omitempty"`
			Remove       bool            `json:"remove,omitempty"`
			Check        bool            `json:"check,omitempty"`
			Agent        *IdentityAgent  `json:"agent,omitempty"`
		}
		if !decodeObject(request.Input, &stop) || stop.Close == nil {
			return nil, invalid()
		}
		input.IdentityID, input.ExpectedName = stop.IdentityID, stop.ExpectedName
		action.Close, action.Now, action.Seen, action.Remove = *stop.Close, stop.Now, stop.Seen, stop.Remove
		action.Check, action.Agent = stop.Check, stop.Agent
		if (action.Now || len(action.Seen) != 0) && action.Agent == nil {
			return nil, invalid() // A yes is always about one agent.
		}
	} else if !decodeObject(request.Input, &input) {
		return nil, invalid()
	}
	if !validOpsReferenceID(string(input.IdentityID)) || input.ExpectedName == nil ||
		input.Anyway != nil && !validOpsReferenceID(string(input.Anyway.BindingID)) {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	if s.identityAction == nil {
		return nil, unavailable()
	}
	if (action.Now || len(action.Seen) != 0 || input.Anyway != nil) && (s.isPerson == nil || !s.isPerson(ctx)) {
		command := " rm --force -- "
		if action.Stop {
			command = " stop -- "
		}
		return nil, &Fault{Code: core.HumanRequired,
			Message: "Only the user can decide this, on their own terminal: " + flavor.Binary + command + core.CommandWord(*input.ExpectedName)}
	}
	action.ID, action.ExpectedName, action.Anyway = input.IdentityID, *input.ExpectedName, input.Anyway
	return s.identityAction(ctx, s.store, action)
}
