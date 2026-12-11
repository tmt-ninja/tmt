package api

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const (
	opsIdentityHooksRegister = "identityHooks.register"
	opsIdentityHooksPending  = "identityHooks.pending"
	opsIdentityHooksAttempt  = "identityHooks.attempt"
	opsIdentityHooksAck      = "identityHooks.ack"
	apiIdentityHookPageLimit = 16
)

func (s *requestSession) respondIdentityHooks(ctx context.Context, request Request) (any, *Fault) {
	if request.Operation == opsIdentityHooksPending {
		var input struct {
			Consumer string `json:"consumer"`
			Limit    uint32 `json:"limit"`
		}
		if !decodeObject(request.Input, &input) || !storage.ValidIdentityHookConsumer(input.Consumer) ||
			input.Limit == 0 || input.Limit > apiIdentityHookPageLimit {
			return nil, invalid()
		}
		if fault := s.open(ctx); fault != nil {
			return nil, fault
		}
		page, err := s.store.ReadPendingIdentityHooks(ctx, input.Consumer, input.Limit)
		return page, identityHookFault(err)
	}
	var input struct {
		Consumer   string          `json:"consumer"`
		IdentityID core.IdentityID `json:"identityId"`
		Reference  string          `json:"reference"`
	}
	if !decodeObject(request.Input, &input) {
		return nil, invalid()
	}
	hook := storage.IdentityHook{Consumer: input.Consumer, IdentityID: input.IdentityID, Reference: input.Reference}
	if !hook.Valid() {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	switch request.Operation {
	case opsIdentityHooksRegister:
		state, err := s.store.RegisterIdentityHook(ctx, hook)
		return map[string]storage.IdentityHookState{"state": state}, identityHookFault(err)
	case opsIdentityHooksAttempt:
		recorded, err := s.store.RecordIdentityHookAttempt(ctx, hook)
		return map[string]bool{"recorded": recorded}, identityHookFault(err)
	default:
		acknowledged, err := s.store.AcknowledgeIdentityHook(ctx, hook)
		return map[string]bool{"acknowledged": acknowledged}, identityHookFault(err)
	}
}

func identityHookFault(err error) *Fault {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, storage.ErrIdentityHookIdentityMissing):
		return &Fault{Code: "IDENTITY_NOT_FOUND", Message: "The hook identity was not found."}
	case errors.Is(err, storage.ErrIdentityHookMissing):
		return &Fault{Code: "HOOK_NOT_FOUND", Message: "This consumer has no such identity hook."}
	case errors.Is(err, storage.ErrIdentityHookNotPending):
		return &Fault{Code: "HOOK_NOT_PENDING", Message: "The hook's identity has not retired."}
	default:
		return unavailable()
	}
}
