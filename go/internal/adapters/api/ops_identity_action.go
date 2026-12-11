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
}

type IdentityActionExecution func(context.Context, *storage.Storage, IdentityAction) (any, *Fault)

func (s *requestSession) respondIdentityAction(ctx context.Context, request Request) (any, *Fault) {
	var input struct {
		IdentityID   core.IdentityID `json:"identityId"`
		ExpectedName *string         `json:"expectedName"`
	}
	action := IdentityAction{Stop: request.Operation == opsIdentityStop}
	if action.Stop {
		var stop struct {
			IdentityID   core.IdentityID `json:"identityId"`
			ExpectedName *string         `json:"expectedName"`
			Close        *bool           `json:"close"`
		}
		if !decodeObject(request.Input, &stop) || stop.Close == nil {
			return nil, invalid()
		}
		input.IdentityID, input.ExpectedName, action.Close = stop.IdentityID, stop.ExpectedName, *stop.Close
	} else if !decodeObject(request.Input, &input) {
		return nil, invalid()
	}
	if !validOpsReferenceID(string(input.IdentityID)) || input.ExpectedName == nil {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	if s.identityAction == nil {
		return nil, unavailable()
	}
	action.ID, action.ExpectedName = input.IdentityID, *input.ExpectedName
	return s.identityAction(ctx, s.store, action)
}
