package api

import (
	"context"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const opsRequestsSendNow = "requests.sendNow"

// SendNowExecution shares the CLI's release, claim, transport and settlement path.
type SendNowExecution func(context.Context, *storage.Storage, core.IdentityID, core.RequestID, time.Duration) (SendNowResponse, error)

type SendNowResponse struct {
	Status    string         `json:"status"`
	RequestID core.RequestID `json:"requestId"`
	State     string         `json:"state"`
}

func (s *requestSession) respondOpsSendNow(ctx context.Context, request Request) (any, *Fault) {
	id, ok := decodeOpsRequestDetail(request.Input)
	if !ok {
		return nil, invalid()
	}
	if s.dispatchDelivery.Settings == nil || s.sendNow == nil {
		return nil, unavailable()
	}
	settings, err := s.dispatchDelivery.Settings()
	if err != nil {
		return nil, &Fault{Code: "CONFIG_ERROR", Message: "Could not load delivery settings."}
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	if request.Identity == nil {
		return nil, &Fault{Code: "SEND_NOW_NOT_ALLOWED", Message: "Could not send now: only its sender or the owner can send it early"}
	}
	caller, fault := s.resolveExplicitOriginator(ctx, *request.Identity)
	if fault != nil {
		return nil, fault
	}
	response, err := s.sendNow(ctx, s.store, caller.ID, id, settings.PasteDelay)
	if err != nil {
		return nil, sendNowAPIFault(err)
	}
	return response, nil
}

func sendNowAPIFault(err error) *Fault {
	var failure *core.RequestFailure
	if !errors.As(err, &failure) {
		return unavailable()
	}
	switch failure.Code {
	case "SEND_NOW_NOT_FOUND":
		return &Fault{Code: "REQUEST_NOT_FOUND", Message: "Request was not found."}
	case "SEND_NOW_NOT_ALLOWED", "SEND_NOW_NOT_APPLICABLE", "SEND_NOW_CLOSED", "SEND_NOW_UNCONFIRMED", "SEND_NOW_NOT_AVAILABLE",
		"DELIVERY_AWAITING_APPROVAL", "SEND_NOW_UNREACHABLE", "DELIVERY_CHANNEL_UNAVAILABLE", "DELIVERY_UNCERTAIN",
		"RECIPIENT_NOT_AGENT", "MEMBER_PAUSED", "MEMBER_ENDED", "PANE_IN_MODE":
		return &Fault{Code: failure.Code, Message: failure.Message}
	default:
		return unavailable()
	}
}
