package api

import (
	"context"
	"encoding/json/jsontext"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const opsRequestsShow = "requests.show"

func (s *requestSession) respondOpsRequestDetail(ctx context.Context, request Request, now uint64) (any, *Fault) {
	id, ok := decodeOpsRequestDetail(request.Input)
	if !ok {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	detail, err := s.store.ReadRequestHistoryDetail(ctx, id, now)
	if err != nil {
		return nil, unavailable()
	}
	if detail == nil {
		return nil, &Fault{Code: "REQUEST_NOT_FOUND", Message: "Request was not found."}
	}
	sends, fault := s.terminalSendsFor(ctx, []core.RequestID{detail.Attempt.RequestID})
	if fault != nil {
		return nil, fault
	}
	return opsRequestDetailDocument(*detail, sends[detail.Attempt.RequestID], now), nil
}

// opsRequestSender is native item_document's sender object.
type opsRequestSender struct {
	Kind       any `json:"kind"`
	IdentityID any `json:"identityId"`
}

// opsMessageState is native request_history.rs message_state.
type opsMessageState struct {
	State  any `json:"state"`
	Reason struct {
		Code any `json:"code"`
		Text any `json:"text"`
	} `json:"reason"`
	LatestMs    any `json:"latestMs"`
	RemainingMs any `json:"remainingMs"`
	CanSendNow  any `json:"canSendNow"`
}

// opsRequestSummaryDocument is native request_history.rs item_document, in
// its json! order; passthrough is appended as native does.
func opsRequestSummaryDocument(detail core.OrchJobRequest, send *core.TerminalSend, now uint64,
	passthrough *core.RequestHistoryPassthrough) orderedObject {
	attempt, view := detail.Attempt, detail.DeliveryView
	var acknowledged any
	if attempt.Route.Kind == core.RequestRouteInbox {
		acknowledged = detail.RecipientAcknowledged
	}
	state := messageStateDocument(view)
	value := orderedObject{
		{"requestId", attempt.RequestID}, {"parentRequestId", detail.ParentRequestID},
		{"roomId", detail.RoomID}, {"recipientId", attempt.Recipient},
		{"sender", opsRequestSender{attempt.Originator.Kind, attempt.Originator.IdentityID}},
		{"kind", attempt.Kind}, {"origin", attempt.Origin}, {"urgent", detail.Urgent}, {"digestKind", detail.DigestKind},
		{"mode", detail.Mode}, {"preparedAtMs", attempt.PreparedAtMs}, {"delivery", attempt.Status},
		{"messageState", state}, {"recipientAcknowledged", acknowledged}, {"final", opsRequestFinal(detail.Final)},
	}
	if send != nil {
		value.set("terminalSend", opsRequestTerminalSend(*send, now))
	}
	if passthrough != nil {
		value.set("passthrough", opsRequestPassthrough(*passthrough))
	}
	return value
}

func messageStateDocument(view core.DeliveryView) opsMessageState {
	state := opsMessageState{State: view.State, LatestMs: view.LatestMs, RemainingMs: view.RemainingMs, CanSendNow: view.CanSendNow}
	state.Reason.Code, state.Reason.Text = view.Reason, view.ReasonText
	return state
}

// opsRequestDetailDocument is native encode_history_detail: keepReply, then
// prompt, appended after the item.
func opsRequestDetailDocument(detail core.RequestHistoryDetail, send *core.TerminalSend, now uint64) orderedObject {
	value := opsRequestSummaryDocument(detail.OrchJobRequest, send, now, detail.Passthrough)
	if detail.KeepReply {
		value.set("keepReply", true)
	}
	prompt := orderedObject{{"status", detail.Prompt.Status}}
	switch detail.Prompt.Status {
	case core.RequestHistoryPromptRetained:
		prompt = append(prompt, orderedField{"message", detail.Prompt.Message},
			orderedField{"messageBytes", detail.Prompt.MessageBytes}, orderedField{"expiresAtMs", detail.Prompt.ExpiresAtMs})
	case core.RequestHistoryPromptExpired:
		prompt = append(prompt, orderedField{"expiresAtMs", detail.Prompt.ExpiresAtMs})
	}
	value.set("prompt", prompt)
	return value
}

// opsRequestFinal follows native item_document's final_state json! values.
func opsRequestFinal(final core.XFinal) orderedObject {
	value := orderedObject{{"status", final.Status}}
	switch final.Status {
	case core.FinalWithdrawn:
		if final.Withdrawal != nil {
			value = append(value, orderedField{"reason", final.Withdrawal.Reason}, orderedField{"withdrawnAtMs", final.Withdrawal.WithdrawnAtMs})
		}
	case core.FinalRetained:
		value = append(value, orderedField{"submittedAtMs", final.SubmittedAtMs}, orderedField{"bodyBytes", final.BodyBytes},
			orderedField{"expiresAtMs", final.ExpiresAtMs})
		if final.Response != nil {
			value = append(value, orderedField{"response", final.Response})
		}
	case core.FinalExpired, core.FinalUnavailable:
		value = append(value, orderedField{"submittedAtMs", final.SubmittedAtMs}, orderedField{"expiresAtMs", final.ExpiresAtMs})
	}
	return value
}

// opsRequestPassthrough follows native item_document's passthrough json!,
// with inputBatchId appended.
func opsRequestPassthrough(capture core.RequestHistoryPassthrough) orderedObject {
	var answer any
	if a := capture.Answer; a != nil {
		document := orderedObject{{"text", a.Text}, {"truncated", a.Truncated}, {"provider", a.Provider}, {"endedMs", a.EndedMs}}
		if a.ResponseSequence != nil {
			document = append(document, orderedField{"responseId", "rsp_" + strconv.FormatUint(*a.ResponseSequence, 10)})
		}
		answer = document
	}
	value := orderedObject{{"state", capture.State}, {"deliveredAtMs", capture.DeliveredAtMs}, {"boundAtMs", capture.BoundAtMs},
		{"folded", capture.Folded}, {"settledAtMs", capture.SettledAtMs}, {"answer", answer}}
	if capture.InputBatchID != nil {
		value = append(value, orderedField{"inputBatchId", capture.InputBatchID})
	}
	return value
}

// Native request_history.rs caps detail input at 4096 bytes.
func decodeOpsRequestDetail(raw jsontext.Value) (core.RequestID, bool) {
	var wire struct {
		RequestID core.RequestID `json:"requestId"`
	}
	if len(raw) > 4096 || !decodeObject(raw, &wire) {
		return "", false
	}
	return wire.RequestID, validOpsRequestID(wire.RequestID)
}

func validOpsRequestID(requestID core.RequestID) bool {
	id, prefixed := strings.CutPrefix(string(requestID), "req_")
	return prefixed && validOpsReferenceID(id)
}
