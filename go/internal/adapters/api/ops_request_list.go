package api

import (
	"context"
	"encoding/json/jsontext"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const opsRequestsList = "requests.list"

func decodeOpsRecipientHistory(input jsontext.Value) (storage.RecipientHistoryQuery, bool) {
	var wire struct {
		Recipient core.IdentityID `json:"recipientId"`
		Room      *core.RoomID    `json:"roomId"`
		Limit     *uint64         `json:"limit"`
		Before    *struct {
			PreparedAtMs  uint64         `json:"preparedAtMs"`
			SubmittedAtMs *uint64        `json:"submittedAtMs"`
			AnsweredAtMs  *uint64        `json:"answeredAtMs"`
			RequestID     core.RequestID `json:"requestId"`
		} `json:"before"`
		// Null optional fields remain valid in the native default view.
		Originator *string `json:"originatorId"`
		View       *string `json:"view"`
		Member     *string `json:"memberId"`
		Since      *string `json:"since"`
	}
	if len(input) > 4096 || !decodeObject(input, &wire) || !validOpsReferenceID(string(wire.Recipient)) ||
		wire.Room != nil && !validOpsReferenceID(string(*wire.Room)) ||
		wire.Originator != nil || wire.View != nil || wire.Member != nil || wire.Since != nil {
		return storage.RecipientHistoryQuery{}, false
	}
	var before *storage.RequestHistoryBefore
	if cursor := wire.Before; cursor != nil {
		if !validOpsRequestID(cursor.RequestID) || cursor.PreparedAtMs == 0 ||
			!core.ValidJSSafeInteger(cursor.PreparedAtMs) || cursor.SubmittedAtMs != nil || cursor.AnsweredAtMs != nil {
			return storage.RecipientHistoryQuery{}, false
		}
		before = &storage.RequestHistoryBefore{PreparedAtMs: cursor.PreparedAtMs, RequestID: cursor.RequestID}
	}
	limit := uint64(storage.RequestHistoryLimit)
	if wire.Limit != nil {
		limit = *wire.Limit
	}
	if limit == 0 || limit > storage.RequestHistoryMaxLimit {
		return storage.RecipientHistoryQuery{}, false
	}
	return storage.RecipientHistoryQuery{RecipientID: wire.Recipient, RoomID: wire.Room, Before: before, Limit: limit}, true
}

func (s *requestSession) respondOpsRecipientHistory(ctx context.Context, input jsontext.Value, now uint64) (any, *Fault) {
	query, ok := decodeOpsRecipientHistory(input)
	if !ok {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	page, err := s.store.ReadRecipientHistory(ctx, query, now)
	if err != nil {
		return nil, unavailable()
	}
	items := make([]map[string]any, 0, len(page.Items))
	for _, item := range page.Items {
		document := opsRequestSummaryDocument(item.Summary, item.Passthrough)
		document["preview"], document["replyCount"] = item.Preview, item.ReplyCount
		items = append(items, document)
	}
	return map[string]any{"items": items, "nextBefore": page.NextBefore}, nil
}
