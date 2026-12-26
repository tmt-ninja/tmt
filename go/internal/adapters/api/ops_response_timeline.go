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
		Waiting    jsontext.Value  `json:"includeWaiting"`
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
	if wire.Waiting != nil && json.Unmarshal(wire.Waiting, &query.IncludeWaiting) != nil || wire.Waiting.Kind() == 'n' {
		return storage.ResponseTimelineQuery{}, false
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
	entries := make([]orderedObject, 0, len(page.Entries))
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
		Entries    []orderedObject         `json:"entries"`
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

// timelineEntryDocument builds one entry in native capture_batches/read.rs
// insertion order: entryId, kind, inputBatchId, then the kind's fields as
// input_body, bounded_text and acknowledgements append them.
func timelineEntryDocument(row storage.ResponseTimelineEntry) orderedObject {
	entry := orderedObject{{"entryId", timelineEntryID(row.Sequence)}, {"kind", row.Kind}}
	if row.InputBatchID != nil {
		entry = append(entry, orderedField{"inputBatchId", *row.InputBatchID})
	}
	if row.Kind != "input" {
		// An input has sentAtMs: it stands where it was sent.
		entry = append(entry, orderedField{"atMs", row.CreatedMs})
	}
	availability := func() {
		if !row.Retained {
			entry = append(entry, orderedField{"availability", "unavailable"})
			return
		}
		entry = append(entry, orderedField{"availability", "retained"})
		if row.Body != nil {
			entry = append(entry, orderedField{"truncated", row.Body.Truncated},
				orderedField{"originalBytes", row.Body.OriginalBytes}, orderedField{"text", row.Body.Text})
		}
	}
	switch row.Kind {
	case "failure":
		return append(entry, orderedField{"failure", struct {
			Code     *string `json:"code"`
			NextStep string  `json:"nextStep"`
		}{row.Failure, "See the agent's pane."}})
	case "input":
		sender := any(struct{}{})
		if row.Sender != nil {
			sender = row.Sender
		}
		entry = append(entry, orderedField{"requestId", row.RequestID}, orderedField{"delivery", row.Delivery},
			orderedField{"sender", sender})
		if row.Job != nil {
			entry = append(entry, orderedField{"job", row.Job})
		}
		if m := row.Message; m != nil {
			entry = append(entry, orderedField{"sentAtMs", m.SentAtMs}, orderedField{"messageState", messageStateDocument(m.State)})
			if m.KeepReply != "" {
				entry = append(entry, orderedField{"keepReply", m.KeepReply})
			}
		}
		availability()
	case "reply":
		entry = append(entry, orderedField{"requestId", row.RequestID})
		availability()
	case "final":
		entry = append(entry, orderedField{"responseId", "rsp_" + strconv.FormatUint(*row.ResponseSequence, 10)})
		availability()
	}
	if row.Kind == "reply" || row.Kind == "final" {
		acks := row.Acknowledgements
		if acks == nil {
			acks = []storage.ResponseTimelineAck{}
		}
		entry = append(entry, orderedField{"acknowledgementsTruncated", row.AcknowledgementsTruncated},
			orderedField{"acknowledgements", acks})
	}
	return entry
}

// orderedObject encodes its fields in order, as serde_json with
// preserve_order does for native json! values.
type orderedObject []orderedField

type orderedField struct {
	key   string
	value any
}

// set is serde_json's value[key] = v: it replaces an existing key in place
// and appends a new one.
func (o *orderedObject) set(key string, value any) {
	for i := range *o {
		if (*o)[i].key == key {
			(*o)[i].value = value
			return
		}
	}
	*o = append(*o, orderedField{key, value})
}

func (o orderedObject) get(key string) any {
	for _, field := range o {
		if field.key == key {
			return field.value
		}
	}
	return nil
}

func (o orderedObject) MarshalJSON() ([]byte, error) {
	out := []byte{'{'}
	for i, field := range o {
		if i > 0 {
			out = append(out, ',')
		}
		key, err := json.Marshal(field.key)
		if err != nil {
			return nil, err
		}
		value, err := json.Marshal(field.value)
		if err != nil {
			return nil, err
		}
		out = append(append(append(out, key...), ':'), value...)
	}
	return append(out, '}'), nil
}
