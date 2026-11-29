package cli

import (
	"context"
	"io"
	"reflect"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/mcp"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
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
	waker, ok := app.requests.(ports.AdvisoryWaker)
	if !ok {
		return mcpUnavailable()
	}
	settings, err := loadSettings(root)
	if err != nil {
		return bindingFailure("CONFIG_ERROR", "Could not load delivery settings.", 1)
	}
	retention := settings["exchange.retentionDays"].value.(uint64)
	delay := time.Duration(min(settings["pasteEnterDelayMs"].value.(float64), 500) * float64(time.Millisecond))
	value, fault := api.CreateDirectDispatch(ctx, dispatcher, core.DirectDispatchInput{
		OperationID: operation, RecipientID: tool.RecipientID, OriginatorID: identity.ID,
		Message: tool.Message, RetentionDays: retention,
	}, func(ctx context.Context, item core.DispatchItem, wake core.DirectDispatchWake) core.WakeState {
		evidence := core.OrchJobRunWake{SenderName: wake.SenderName, Message: wake.Message}
		return withAdvisoryWakeClaim(ctx, waker, item, func(proof core.AdvisoryWakeProof) core.WakeState {
			return app.deliverDirectAdvisoryWake(ctx, root, waker, item, proof, evidence, delay)
		})
	})
	return mcpDirectResource(value, fault)
}

func mcpDirectResource(value any, fault *api.Fault) output.Report {
	if fault != nil {
		return bindingFailure(fault.Code, fault.Message, 1)
	}
	return mcpDirectReport{body: value}
}

func (app application) deliverDirectAdvisoryWake(ctx context.Context, root home.Root, waker ports.AdvisoryWaker,
	item core.DispatchItem, proof core.AdvisoryWakeProof, wake core.OrchJobRunWake, delay time.Duration,
) core.WakeState {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second+delay)
	defer cancel()
	recipient, binding, err := app.sendNowRecipient(ctx, item.RecipientID)
	if err != nil || recipient == nil || binding == nil {
		return core.WakeUnavailable
	}
	if binding.Server.Host == "tmux" {
		return app.deliverJobAdvisoryWake(ctx, root, waker, item, proof, wake, delay)
	}
	// Non-tmux delivery adapters reverify the exact target under their own
	// channel and before-submit fences.
	current, currentBinding, err := app.sendNowRecipient(ctx, item.RecipientID)
	if err != nil || current == nil || *current != *recipient || !reflect.DeepEqual(currentBinding, binding) {
		return core.WakeUnavailable
	}
	if eligible, err := waker.AdvisoryWakeEligible(ctx, proof); err != nil || !eligible || ctx.Err() != nil {
		return core.WakeUnavailable
	}
	notice := jobWakeNotice(item, wake)
	var outcome ports.DeliveryOutcome
	if binding.Server.Host == "pty" {
		outcome, err = pty.DeliverMember(ctx, root, *recipient, *binding, notice, delay)
	} else {
		outcome, err = host.DeliverExternal(ctx, root, process.Runner{}, *recipient, *binding, notice, delay)
	}
	switch {
	case outcome == ports.DeliveryDelivered && err == nil:
		return core.WakeSent
	case outcome == ports.DeliveryNotStarted:
		return core.WakeUnavailable
	default:
		return core.WakeUncertain
	}
}
