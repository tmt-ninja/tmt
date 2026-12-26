package cli

import (
	"context"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/adapters/profile"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type replyCapturer interface {
	ReplyCapturingDriver(context.Context, core.IdentityID) (core.DriverName, error)
	StartReplyCapture(context.Context, core.RequestID, string) (bool, error)
}

// releasedRequest is one claimed request about to be typed alone.
type releasedRequest struct {
	ID           core.RequestID
	Recipient    core.IdentityID
	Message      string
	Preamble     string
	RemoteDevice string
	Sender       string
	Receipt      string
	Thread       *output.RequestThreadRoot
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
	return requestText(ctx, requests, request, driver != "")
}

// requestText types the captured frame, after its capture starts, when the
// recipient captures replies; talk passes the selection it froze before
// storing (talk_command.rs:402-413), the released routes their fresh read.
func requestText(ctx context.Context, requests replyCapturer, request releasedRequest, captured bool) (string, bool, error) {
	prefix := output.RemotePrefix(request.RemoteDevice)
	var text string
	if captured {
		text = prefix + output.CapturedRequest(request.Message, request.Sender, request.Thread)
	} else {
		text = prefix + output.RequestFrame(request.Message, request.Sender, string(request.ID), request.Receipt, request.Thread)
	}
	// Only the configured preamble is added outside the rendered message.
	// The capture must see exactly the same text as the transport.
	if request.Preamble != "" {
		text = "[SYSTEM: " + output.EscapeFrameText(request.Preamble) + "]\n\n" + text
	}
	if !captured {
		return text, true, nil
	}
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
) (bool, *output.Failure) {
	request := &output.RequestFailure{RequestID: string(id)}
	driver, err := app.requests.ReplyCapturingDriver(ctx, recipient.ID)
	if err != nil {
		// state_error's Repository branch is only correlated: the request,
		// no target (talk_command.rs:182-188, 204-224).
		fallback := &output.Failure{Code: "REQUEST_STATE_ERROR", Message: "Request state failed before transport; no message was sent.", Status: 1}
		failure := requestStorageFailure(plan.root, err, "No message was sent; inspect the retained request before retrying.", fallback)
		failure.Request = request
		failure.Suggestion = fmt.Sprintf("Inspect with '"+flavor.Binary+" result %s' and '"+flavor.Binary+" check %s' before deciding whether to retry.", id, plan.target)
		return false, failure
	}
	if driver == "" {
		return false, nil
	}
	if driver != core.DriverAgy {
		return true, nil
	}
	hooked, failure := app.agySeatHooked(ctx, plan.root, recipient.ID)
	if failure != nil || hooked {
		return hooked, failure
	}
	// correlation.error: the request and the target with its pane.
	target := &output.TargetFailure{Target: plan.target, Pane: binding.PaneID,
		Identity: &output.TargetIdentity{Name: string(recipient.Name), CanonicalName: recipient.CanonicalName}}
	return false, &output.Failure{Code: "REPLY_CAPTURE_UNAVAILABLE", Status: 1,
		Message: fmt.Sprintf("%s runs %s, whose reply TMT records from its turn-end hook, and that hook is not installed. Nothing was sent.", plan.target, driver),
		Request: request, Target: target,
		Suggestion: fmt.Sprintf("Install it with `"+flavor.Binary+" setup %s`, then send again.", driver)}
}

// agySeatHooked checks the hooks file the recipient itself runs with, which
// for an isolated seat is its profile's and not the person's.
func (app application) agySeatHooked(ctx context.Context, root home.Root, recipient core.IdentityID) (bool, *output.Failure) {
	profileRoot := ""
	if app.store != nil {
		snapshot, failure := readResumeSnapshot(ctx, app.store, identitySelection{explicit: new(string(recipient))}, false)
		if failure != nil {
			return false, failure
		}
		if preset := snapshot.LaunchPreset; preset != nil && preset.Profile != "" {
			profileRoot = profile.Directory(root, preset.Profile, string(core.DriverAgy))
		}
	}
	return agy.SeatHasStopObserver(profileRoot), nil
}
