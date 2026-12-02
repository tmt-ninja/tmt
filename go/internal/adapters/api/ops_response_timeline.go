package api

import (
	"context"
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const opsResponsesTimeline = "responses.timeline"

func decodeOpsResponseTimeline(input jsontext.Value, now uint64) (storage.ResponseTimelineQuery, bool) {
	var wire struct {
		IdentityID core.IdentityID `json:"identityId"`
		Limit      jsontext.Value  `json:"limit"`
		Before     jsontext.Value  `json:"before"`
	}
	if !decodeObject(input, &wire) || !validOpsReferenceID(string(wire.IdentityID)) {
		return storage.ResponseTimelineQuery{}, false
	}
	query := storage.ResponseTimelineQuery{IdentityID: wire.IdentityID, Limit: 50, NowMs: now}
	if wire.Limit != nil && (wire.Limit.Kind() != '0' || json.Unmarshal(wire.Limit, &query.Limit) != nil ||
		query.Limit == 0 || query.Limit > 50) {
		return storage.ResponseTimelineQuery{}, false
	}
	if wire.Before != nil {
		var cursor string
		if wire.Before.Kind() != '"' || json.Unmarshal(wire.Before, &cursor) != nil {
			return storage.ResponseTimelineQuery{}, false
		}
		digits, prefixed := strings.CutPrefix(cursor, "ce_")
		value, err := strconv.ParseUint(digits, 10, 64)
		if !prefixed || err != nil || value == 0 || !core.ValidJSSafeInteger(value) || strconv.FormatUint(value, 10) != digits {
			return storage.ResponseTimelineQuery{}, false
		}
		query.BeforeSequence = &value
	}
	return query, true
}

func (s *requestSession) respondOpsResponseTimeline(ctx context.Context, request Request, now uint64) (any, *Fault) {
	query, ok := decodeOpsResponseTimeline(request.Input, now)
	if !ok {
		return nil, invalid()
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	page, err := s.store.ReadResponseTimeline(ctx, query)
	if err != nil {
		return nil, unavailable()
	}
	entries := make([]map[string]any, 0, len(page.Entries))
	for _, row := range page.Entries {
		entries = append(entries, timelineEntryDocument(row))
	}
	responses := make([]opsRecentResponseItem, 0, len(page.Responses))
	for _, row := range page.Responses {
		responses = append(responses, projectOpsRecentResponse(row))
	}
	// Field order follows native capture_batches/read.rs, then the API's
	// appended capture status.
	doc := struct {
		IdentityID core.IdentityID         `json:"identityId"`
		Entries    []map[string]any        `json:"entries"`
		Responses  []opsRecentResponseItem `json:"responses"`
		Coverage   opsResponseCoverage     `json:"coverage"`
		NextBefore *string                 `json:"nextBefore,omitempty"`
		Capture    *opsResponseCapture     `json:"capture,omitempty"`
	}{IdentityID: query.IdentityID, Entries: entries, Responses: responses,
		Coverage: opsResponseCoverage{OlderDropped: page.OlderDropped}}
	if page.NextBefore != nil {
		next := timelineEntryID(*page.NextBefore)
		doc.NextBefore = &next
	}
	doc.Capture = opsCaptureStatus(page.RememberedDriver)
	return doc, nil
}

func timelineEntryID(sequence uint64) string {
	return "ce_" + strconv.FormatUint(sequence, 10)
}

func timelineEntryDocument(row storage.ResponseTimelineEntry) map[string]any {
	entry := map[string]any{"entryId": timelineEntryID(row.Sequence), "kind": row.Kind}
	if row.InputBatchID != nil {
		entry["inputBatchId"] = *row.InputBatchID
	}
	if row.Kind == "failure" {
		entry["failure"] = map[string]any{"code": row.Failure, "nextStep": "See the agent's pane."}
		return entry
	}
	entry["availability"] = "unavailable"
	if row.Retained {
		entry["availability"] = "retained"
	}
	if row.Body != nil {
		entry["text"], entry["originalBytes"], entry["truncated"] = row.Body.Text, row.Body.OriginalBytes, row.Body.Truncated
	}
	switch row.Kind {
	case "input":
		entry["requestId"], entry["delivery"], entry["sender"] = row.RequestID, row.Delivery, row.Sender
	case "reply":
		entry["requestId"] = row.RequestID
	case "final":
		entry["responseId"] = "rsp_" + strconv.FormatUint(*row.ResponseSequence, 10)
	}
	if row.Kind == "reply" || row.Kind == "final" {
		acks := row.Acknowledgements
		if acks == nil {
			acks = []storage.ResponseTimelineAck{}
		}
		entry["acknowledgements"], entry["acknowledgementsTruncated"] = acks, row.AcknowledgementsTruncated
	}
	return entry
}
