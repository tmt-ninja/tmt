package cli

import (
	"context"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) talkPassthrough(ctx context.Context, plan talkPlan, recipient *core.Identity,
	binding *core.Binding, pane directTalkPane, req core.PrepareRequest,
) output.Report {
	report := talkReport{RequestID: req.RequestID, Target: plan.target, Mode: "passthrough", Pane: pane.snapshot.Pane.PaneID}
	if recipient != nil {
		report.Identity = &output.TargetIdentity{Name: string(recipient.Name), CanonicalName: recipient.CanonicalName}
	}
	person, err := app.identityIsPerson(ctx, req.Originator.IdentityID)
	if err != nil {
		return report.stateFailure(plan.root, err, false)
	}
	live := recipient != nil && binding != nil && binding.Session.RuntimeState != "ended" &&
		!app.talkBindingLost(ctx, *recipient, *binding)
	if live {
		report.Pane = binding.PaneID
	}
	if !person {
		return passthroughRefusal(report, "PASSTHROUGH_NOT_ALLOWED",
			"Passthrough types a person's own message into a pane, and the sender is not marked as a person. Nothing was sent.", "")
	}
	if !app.caller.isPerson(ctx) {
		return passthroughRefusal(report, "PASSTHROUGH_NOT_ALLOWED", "Only a person can type a message directly. Nothing was sent.", "Send a request without --passthrough.")
	}
	if !live {
		return passthroughRefusal(report, "PASSTHROUGH_UNAVAILABLE",
			fmt.Sprintf("%s has no live pane to type into. Nothing was sent.", plan.target),
			"Send it as a request instead: run the command again without --passthrough.")
	}
	if _, ok := app.requests.(ports.PassthroughWaker); !ok {
		return report.stateFailure(plan.root, nil, false)
	}
	// Native preparation.rs: the passthrough gate (:210-212) comes first, then
	// the same idle flush as an ordinary talk (:236-259), then the store.
	app.flushTalkRecipient(ctx, plan, *recipient, binding)
	req.Wait = false
	req.Route = core.RequestRoute{Kind: core.RequestRouteInbox, Recipient: &recipient.ID}
	req.Recipient = &recipient.ID
	req.DeliveryPolicy.Mode = core.RequestDeliveryPassthrough
	prepared, err := app.requests.Enqueue(ctx, req)
	if err != nil {
		return talkFailure(err)
	}
	target := delivery.PasteTarget{
		Pane:    ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID},
		Binding: binding, Identity: *recipient,
	}
	return app.deliverQueuedTalk(ctx, plan, target, prepared, report, false, "")
}

func passthroughRefusal(report talkReport, code, message, suggestion string) *output.Failure {
	return &output.Failure{
		Code: code, Message: message, Status: 1, Suggestion: suggestion,
		Request: &output.RequestFailure{RequestID: string(report.RequestID)},
		Target:  &output.TargetFailure{Target: report.Target, Pane: report.Pane, Identity: report.Identity},
	}
}
