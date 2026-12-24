package api

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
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
}

// IdentityAnyway names the agent that the person was asked about.
type IdentityAnyway struct {
	BindingID core.BindingID `json:"bindingId"`
	Process   uint64         `json:"process,omitempty"`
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
		}
		if !decodeObject(request.Input, &stop) || stop.Close == nil {
			return nil, invalid()
		}
		input.IdentityID, input.ExpectedName = stop.IdentityID, stop.ExpectedName
		action.Close, action.Now = *stop.Close, stop.Now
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
	if (action.Now || input.Anyway != nil) && (s.isPerson == nil || !s.isPerson(ctx)) {
		return nil, &Fault{Code: core.HumanRequired, Message: "Only a person may end an agent at once or delete a member whose agent may still run. Nothing was changed."}
	}
	action.ID, action.ExpectedName, action.Anyway = input.IdentityID, *input.ExpectedName, input.Anyway
	return s.identityAction(ctx, s.store, action)
}
