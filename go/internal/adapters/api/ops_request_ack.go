package api

import (
	"context"
	"encoding/json/jsontext"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const opsRequestsAck = "requests.ack"

type requestAckItem struct {
	RequestID core.RequestID `json:"requestId"`
	Revision  uint64         `json:"revision"`
}

type requestAckOutcome struct {
	requestAckItem
	Status  string  `json:"status"`
	Current *uint64 `json:"current,omitzero"`
}

func decodeOpsRequestAck(input jsontext.Value) ([]requestAckItem, bool) {
	const maxItems, maxInputBytes = 50, 8 * 1024
	var wire struct {
		Items []requestAckItem `json:"items"`
	}
	if len(input) > maxInputBytes || !decodeObject(input, &wire) || len(wire.Items) == 0 || len(wire.Items) > maxItems {
		return nil, false
	}
	seen := make(map[core.RequestID]struct{}, len(wire.Items))
	for _, item := range wire.Items {
		if !validOpsRequestID(item.RequestID) || item.Revision == 0 || !core.ValidJSSafeInteger(item.Revision) {
			return nil, false
		}
		if _, duplicate := seen[item.RequestID]; duplicate {
			return nil, false
		}
		seen[item.RequestID] = struct{}{}
	}
	return wire.Items, true
}

func (s *requestSession) resolveExplicitOriginator(ctx context.Context, selector string) (*core.Identity, *Fault) {
	var identity *core.Identity
	err := s.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		identity, err = core.ResolveIdentity(tx.Identities(), selector)
		return err
	})
	if err != nil {
		return nil, unavailable()
	}
	if identity == nil {
		return nil, &Fault{Code: "NAME_NOT_FOUND", Message: "Explicit originator identity was not found."}
	}
	return identity, nil
}

func (s *requestSession) respondOpsRequestAck(ctx context.Context, request Request) (any, *Fault) {
	items, ok := decodeOpsRequestAck(request.Input)
	if !ok {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	if request.Identity == nil {
		return nil, invalid()
	}
	caller, fault := s.resolveExplicitOriginator(ctx, *request.Identity)
	if fault != nil {
		return nil, fault
	}

	// Each item settles under its own canonical writer, in the caller's order.
	service := storage.NewRequestService(s.store, dispatchWallClock{})
	results := make([]requestAckOutcome, 0, len(items))
	for _, item := range items {
		ack, err := service.AckX(ctx, caller.ID, core.XOutgoing, item.RequestID, item.Revision)
		outcome, fault := projectRequestAck(item, ack, err)
		if fault != nil {
			return nil, fault
		}
		results = append(results, outcome)
	}
	return struct {
		Items []requestAckOutcome `json:"items"`
	}{Items: results}, nil
}

func projectRequestAck(item requestAckItem, ack core.AckResult, err error) (requestAckOutcome, *Fault) {
	out := requestAckOutcome{requestAckItem: item}
	if err == nil {
		out.Status = "already"
		if ack.Changed {
			out.Status = "acknowledged"
		}
		return out, nil
	}
	var failure *core.RequestFailure
	if errors.As(err, &failure) {
		switch failure.Code {
		case "X_NOT_FOUND":
			out.Status = "notFound"
			return out, nil
		case "X_REVISION_CONFLICT":
			if failure.CurrentRevision != nil {
				out.Status, out.Current = "conflict", failure.CurrentRevision
				return out, nil
			}
		case "X_INPUT_INVALID":
			return out, invalid()
		}
	}
	return out, unavailable()
}
