package cli

import (
	"context"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type replyCapturer interface {
	ReplyCapturingDriver(context.Context, core.IdentityID) (core.DriverName, error)
	StartReplyCapture(context.Context, core.RequestID, string) (bool, error)
}

// releasedRequest is one claimed request about to be typed alone.
type releasedRequest struct {
	ID        core.RequestID
	Recipient core.IdentityID
	Message   string
	Sender    string
	Receipt   string
	Thread    *output.RequestThreadRoot
}

// releasedRequestText is the text step of native delivery.rs
// deliver_released (:221-243), shared by talk, API dispatch wake and
// send-now. A recipient whose driver captures replies (#7126) gets the
// captured frame (request_frame::captured_request: no reply command or
// receipt), and its capture starts on exactly that text before anything is
// typed; false means the request is no longer a claimed, unanswered one and
// nothing may be typed. Other recipients get the ordinary request frame.
func releasedRequestText(ctx context.Context, requests replyCapturer, request releasedRequest) (string, bool, error) {
	driver, err := requests.ReplyCapturingDriver(ctx, request.Recipient)
	if err != nil {
		return "", false, err
	}
	if driver == "" {
		return output.RequestFrame(request.Message, request.Sender, string(request.ID), request.Receipt, request.Thread), true, nil
	}
	text := output.CapturedRequest(request.Message, request.Sender, request.Thread)
	started, err := requests.StartReplyCapture(ctx, request.ID, text)
	if err != nil || !started {
		return "", false, err
	}
	return text, true, nil
}

// talkReplyCapture is native talk preparation.rs reply_capture (:390-418)
// for a live bound recipient, before anything is stored: a storage error is
// state_error(Repository, false) through Failure::storage_access, and a
// capturing driver whose turn-end hook is not installed refuses the talk.
func (app application) talkReplyCapture(ctx context.Context, plan talkPlan, recipient core.Identity, binding core.Binding,
	id core.RequestID,
) *output.Failure {
	target := &output.TargetFailure{Target: plan.target, Pane: binding.PaneID,
		Identity: &output.TargetIdentity{Name: string(recipient.Name), CanonicalName: recipient.CanonicalName}}
	request := &output.RequestFailure{RequestID: string(id)}
	driver, err := app.requests.ReplyCapturingDriver(ctx, recipient.ID)
	if err != nil {
		fallback := &output.Failure{Code: "REQUEST_STATE_ERROR", Message: "Request state failed before transport; no message was sent.", Status: 1}
		failure := storageAccessFailure(plan.root, err, "No message was sent; inspect the retained request before retrying.", fallback)
		failure.Request, failure.Target = request, target
		failure.Suggestion = fmt.Sprintf("Inspect with '"+flavor.Binary+" result %s' and '"+flavor.Binary+" check %s' before deciding whether to retry.", id, plan.target)
		return failure
	}
	if driver == "" || driver != core.DriverAgy || agy.HasSetupStopObserver() {
		return nil
	}
	return &output.Failure{Code: "REPLY_CAPTURE_UNAVAILABLE", Status: 1,
		Message: fmt.Sprintf("%s runs %s, whose reply TMT records from its turn-end hook, and that hook is not installed. Nothing was sent.", plan.target, driver),
		Request: request, Target: target,
		Suggestion: fmt.Sprintf("Install it with `"+flavor.Binary+" setup %s`, then send again.", driver)}
}
