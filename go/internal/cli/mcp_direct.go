package cli

import (
	"context"
	"io"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/mcp"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type mcpDirectReport struct{ body any }

func (r mcpDirectReport) JSON() any                { return r.body }
func (mcpDirectReport) Human(io.Writer) error      { return nil }
func (mcpDirectReport) HumanStream() output.Stream { return output.Stdout }
func (mcpDirectReport) ExitStatus() int            { return 0 }

func (app application) callMCPDispatch(ctx context.Context, root home.Root, identity *core.Identity, tool mcp.ToolCall) output.Report {
	dispatcher, ok := app.requests.(ports.DirectDispatcher)
	if !ok {
		return mcpUnavailable()
	}
	operation := core.DispatchOperationID(tool.OperationID)
	if tool.Name == "tmt_operation" {
		value, fault := api.ReadDispatchReceipt(ctx, dispatcher, operation)
		return mcpDirectResource(value, fault)
	}
	// Native mcp_command.rs:66-72 runs tmt_send as api::Request::Dispatch,
	// whose first wake is dispatch::wake_direct (api/dispatch.rs:119): the
	// same direct wake as the API, never a screen-gated advisory one.
	store, stored := app.store.(*storage.Storage)
	service, serviced := app.requests.(*storage.RequestService)
	if !stored || !serviced {
		return mcpUnavailable()
	}
	settings, err := loadSettings(root)
	if err != nil {
		return bindingFailure("CONFIG_ERROR", "Could not load delivery settings.", 1)
	}
	retention := settings["exchange.retentionDays"].value.(uint64)
	delay := time.Duration(min(settings["pasteEnterDelayMs"].value.(float64), 500) * float64(time.Millisecond))
	wake := app.apiDispatchDelivery(root).Wake
	value, fault := api.CreateDirectDispatch(ctx, dispatcher, core.DirectDispatchInput{
		OperationID: operation, RecipientID: tool.RecipientID, OriginatorID: identity.ID,
		Message: tool.Message, RetentionDays: retention,
	}, func(ctx context.Context, item core.DispatchItem, direct core.DirectDispatchWake) core.WakeState {
		return wake(ctx, store, service, item, direct, core.RequestDeliveryRequest, delay)
	})
	return mcpDirectResource(value, fault)
}

func mcpDirectResource(value any, fault *api.Fault) output.Report {
	if fault != nil {
		return bindingFailure(fault.Code, fault.Message, 1)
	}
	return mcpDirectReport{body: value}
}
