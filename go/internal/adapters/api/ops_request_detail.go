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
	return opsRequestDetailDocument(*detail), nil
}

func opsRequestSummaryDocument(detail core.OrchJobRequest, passthrough *core.RequestHistoryPassthrough) map[string]any {
	attempt, view := detail.Attempt, detail.DeliveryView
	var acknowledged any
	if attempt.Route.Kind == core.RequestRouteInbox {
		acknowledged = detail.RecipientAcknowledged
	}
	value := map[string]any{
		"requestId": attempt.RequestID, "parentRequestId": detail.ParentRequestID,
		"roomId": detail.RoomID, "recipientId": attempt.Recipient,
		"sender": map[string]any{"kind": attempt.Originator.Kind, "identityId": attempt.Originator.IdentityID},
		"kind":   attempt.Kind, "origin": attempt.Origin, "urgent": detail.Urgent, "digestKind": detail.DigestKind,
		"mode": detail.Mode, "preparedAtMs": attempt.PreparedAtMs, "delivery": attempt.Status,
		"messageState": map[string]any{
			"state": view.State, "reason": map[string]any{"code": view.Reason, "text": view.ReasonText},
			"latestMs": view.LatestMs, "remainingMs": view.RemainingMs, "canSendNow": view.CanSendNow,
		},
		"recipientAcknowledged": acknowledged, "final": opsRequestFinal(detail.Final),
	}
	if passthrough != nil {
		value["passthrough"] = opsRequestPassthrough(*passthrough)
	}
	return value
}

func opsRequestDetailDocument(detail core.RequestHistoryDetail) map[string]any {
	value := opsRequestSummaryDocument(detail.OrchJobRequest, detail.Passthrough)
	prompt := map[string]any{"status": detail.Prompt.Status}
	switch detail.Prompt.Status {
	case core.RequestHistoryPromptRetained:
		prompt["message"], prompt["messageBytes"] = detail.Prompt.Message, detail.Prompt.MessageBytes
		prompt["expiresAtMs"] = detail.Prompt.ExpiresAtMs
	case core.RequestHistoryPromptExpired:
		prompt["expiresAtMs"] = detail.Prompt.ExpiresAtMs
	}
	value["prompt"] = prompt
	if detail.KeepReply {
		value["keepReply"] = true
	}
	return value
}

func opsRequestFinal(final core.XFinal) map[string]any {
	value := map[string]any{"status": final.Status}
	switch final.Status {
	case core.FinalWithdrawn:
		if final.Withdrawal != nil {
			value["reason"], value["withdrawnAtMs"] = final.Withdrawal.Reason, final.Withdrawal.WithdrawnAtMs
		}
	case core.FinalRetained, core.FinalExpired, core.FinalUnavailable:
		value["submittedAtMs"], value["expiresAtMs"] = final.SubmittedAtMs, final.ExpiresAtMs
		if final.Status == core.FinalRetained {
			value["bodyBytes"] = final.BodyBytes
			if final.Response != nil {
				value["response"] = final.Response
			}
		}
	}
	return value
}

func opsRequestPassthrough(capture core.RequestHistoryPassthrough) map[string]any {
	value := map[string]any{
		"state": capture.State, "deliveredAtMs": capture.DeliveredAtMs, "boundAtMs": capture.BoundAtMs,
		"folded": capture.Folded, "settledAtMs": capture.SettledAtMs, "answer": nil,
	}
	if capture.InputBatchID != nil {
		value["inputBatchId"] = capture.InputBatchID
	}
	if answer := capture.Answer; answer != nil {
		document := map[string]any{"text": answer.Text, "truncated": answer.Truncated, "provider": answer.Provider, "endedMs": answer.EndedMs}
		if answer.ResponseSequence != nil {
			document["responseId"] = "rsp_" + strconv.FormatUint(*answer.ResponseSequence, 10)
		}
		value["answer"] = document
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
