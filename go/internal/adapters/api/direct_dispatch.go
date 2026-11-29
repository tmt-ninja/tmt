package api

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/orchestration"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const dispatchShow = "dispatch.show"

func decodeDispatchShow(input jsontext.Value) (core.DispatchOperationID, bool) {
	var wire struct {
		OperationID core.DispatchOperationID `json:"operationId"`
	}
	if err := json.Unmarshal(input, &wire, json.RejectUnknownMembers(true)); err != nil {
		return "", false
	}
	return wire.OperationID, wire.OperationID.Valid()
}

// ReadDispatchReceipt returns the immutable local receipt without replaying work.
func ReadDispatchReceipt(ctx context.Context, dispatcher ports.DirectDispatcher, id core.DispatchOperationID) (core.DispatchReceipt, *Fault) {
	if !id.Valid() {
		return core.DispatchReceipt{}, invalid()
	}
	receipt, err := dispatcher.ReadDispatchReceipt(ctx, id)
	if err != nil {
		return core.DispatchReceipt{}, unavailable()
	}
	if receipt == nil {
		return core.DispatchReceipt{}, &Fault{Code: "DISPATCH_NOT_FOUND", Message: "Operation receipt was not found."}
	}
	if receipt.OperationID != id || !receipt.Valid() {
		return core.DispatchReceipt{}, unavailable()
	}
	return *receipt, nil
}

// CreateDirectDispatch accepts through the canonical writer and optionally
// sends one advisory wake only from the fresh queued result.
func CreateDirectDispatch(ctx context.Context, dispatcher ports.DirectDispatcher, input core.DirectDispatchInput,
	wake func(context.Context, core.DispatchItem, core.DirectDispatchWake) core.WakeState,
) (orchestration.DispatchView, *Fault) {
	result, err := dispatcher.DispatchDirect(ctx, input)
	if err != nil {
		return orchestration.DispatchView{}, directDispatchFault(err)
	}
	receipt := result.Receipt
	if !receipt.Valid() || receipt.OperationID != input.OperationID ||
		len(receipt.Items) != 1 || receipt.Items[0].RecipientID != input.RecipientID {
		return orchestration.DispatchView{}, unavailable()
	}
	view := orchestration.DispatchView{DispatchReceipt: receipt}
	item := receipt.Items[0]
	if result.Created && item.Acceptance == core.DispatchQueued && result.Wake != nil && wake != nil {
		view.SetWake(wake(ctx, item, *result.Wake))
	}
	return view, nil
}

func directDispatchFault(err error) *Fault {
	var failure *core.RequestFailure
	if !errors.As(err, &failure) {
		return unavailable()
	}
	message := "Dispatch could not be confirmed; retain the operation ID and recover its receipt."
	switch failure.Code {
	case "NAME_NOT_FOUND":
		message = "Saved originator identity was not found."
	case "MCP_SAVED_IDENTITY_REQUIRED":
		message = "MCP requires an existing saved identity."
	}
	return &Fault{Code: failure.Code, Message: message}
}
