package cli

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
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
