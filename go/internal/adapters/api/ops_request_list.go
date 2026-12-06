package api

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/jsontext"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

const opsRequestsList = "requests.list"

type requestListInput struct {
	query        storage.RequestHistoryQuery
	answers      bool
	conversation *requestConversationInput
}

func decodeOpsRequestList(input jsontext.Value) (requestListInput, bool) {
	var wire struct {
		Recipient *core.IdentityID `json:"recipientId"`
		Room      *core.RoomID     `json:"roomId"`
		Limit     *uint64          `json:"limit"`
		Before    *struct {
			PreparedAtMs  *uint64        `json:"preparedAtMs"`
			SubmittedAtMs *uint64        `json:"submittedAtMs"`
			AnsweredAtMs  *uint64        `json:"answeredAtMs"`
			RequestID     core.RequestID `json:"requestId"`
		} `json:"before"`
		Originator *core.IdentityID `json:"originatorId"`
		View       *string          `json:"view"`
		Member     *core.IdentityID `json:"memberId"`
		Since      *string          `json:"since"`
	}
	var out requestListInput
	if len(input) > 4096 || !decodeObject(input, &wire) ||
		wire.Recipient != nil && !validOpsReferenceID(string(*wire.Recipient)) ||
		wire.Room != nil && !validOpsReferenceID(string(*wire.Room)) ||
		wire.Originator != nil && !validOpsReferenceID(string(*wire.Originator)) {
		return out, false
	}
	view := ""
	if wire.View != nil {
		view = *wire.View
	}
	q := storage.RequestHistoryQuery{RecipientID: wire.Recipient, OriginatorID: wire.Originator, RoomID: wire.Room}
	q.Limit = storage.RequestHistoryLimit
	switch {
	case (view == "results" || view == "answers") && wire.Originator != nil && wire.Room == nil:
		out.answers = view == "answers"
		if out.answers && wire.Recipient != nil {
			return requestListInput{}, false
		}
		q.Limit = storage.RequestResultsLimit
	case view == "conversation" && wire.Member != nil && wire.Originator == nil && wire.Recipient == nil && wire.Room == nil:
		if !validOpsReferenceID(string(*wire.Member)) || wire.Since != nil && !validHistoryPosition(*wire.Since) {
			return requestListInput{}, false
		}
		out.conversation = &requestConversationInput{member: *wire.Member, since: wire.Since}
	case wire.View == nil && wire.Originator == nil && (wire.Recipient != nil || wire.Room != nil):
	default:
		return requestListInput{}, false
	}
	if out.conversation == nil && !out.answers && (wire.Member != nil || wire.Since != nil && (wire.Recipient != nil || wire.Room == nil)) {
		return requestListInput{}, false
	}
	if out.conversation == nil && !out.answers && wire.Since != nil {
		if !validHistoryPosition(*wire.Since) {
			return requestListInput{}, false
		}
		q.Since = &storage.RoomHistorySince{Position: decodeRoomHistoryPosition(*q.RoomID, *wire.Since)}
	}
	if cursor := wire.Before; cursor != nil {
		time := cursor.PreparedAtMs
		switch {
		case q.OriginatorID == nil && cursor.SubmittedAtMs == nil && cursor.AnsweredAtMs == nil:
		case out.answers && cursor.PreparedAtMs == nil && cursor.SubmittedAtMs == nil:
			time = cursor.AnsweredAtMs
		case q.OriginatorID != nil && !out.answers && cursor.PreparedAtMs == nil && cursor.AnsweredAtMs == nil:
			time = cursor.SubmittedAtMs
		default:
			return requestListInput{}, false
		}
		if time == nil || *time == 0 || !core.ValidJSSafeInteger(*time) || !validOpsRequestID(cursor.RequestID) {
			return requestListInput{}, false
		}
		q.Before = &storage.RequestHistoryBefore{AtMs: *time, RequestID: cursor.RequestID}
	}
	if wire.Limit != nil {
		q.Limit = *wire.Limit
	}
	if q.Limit == 0 || q.Limit > storage.RequestHistoryMaxLimit {
		return requestListInput{}, false
	}
	out.query = q
	return out, true
}

func validHistoryPosition(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func roomHistoryTag(id core.RoomID) string {
	return historyPositionTag("tmt-room-position-v1", string(id))
}

func historyPositionTag(domain, scope string) string {
	hash := sha256.New()
	hash.Write([]byte(domain))
	hash.Write(binary.BigEndian.AppendUint64(nil, uint64(len(scope))))
	hash.Write([]byte(scope))
	return hex.EncodeToString(hash.Sum(nil)[:6])
}

func decodeRoomHistoryPosition(id core.RoomID, s string) *uint64 {
	parts := strings.Split(s, "-")
	if len(parts) != 3 || parts[0] != "r1" || parts[1] != roomHistoryTag(id) {
		return nil
	}
	at, err := strconv.ParseUint(parts[2], 16, 64)
	if err != nil || !core.ValidJSSafeInteger(at) {
		return nil
	}
	return &at
}

func (s *requestSession) respondOpsRequestList(ctx context.Context, input jsontext.Value, now uint64) (any, *Fault) {
	in, ok := decodeOpsRequestList(input)
	if !ok {
		return nil, invalid()
	}
	query := in.query
	if in.conversation != nil {
		return s.respondOpsConversation(ctx, *in.conversation, query.Before, query.Limit, now)
	}
	if fault := s.open(ctx); fault != nil {
		return nil, fault
	}
	if in.answers {
		page, err := s.store.ReadRequestAnswers(ctx, *query.OriginatorID, query.Before, query.Limit, now)
		if err != nil {
			return nil, unavailable()
		}
		return requestAnswersDocument(page), nil
	}
	page, err := s.store.ReadRequestHistoryPage(ctx, query, now)
	if err != nil {
		return nil, unavailable()
	}
	ids := make([]core.RequestID, 0, len(page.Items))
	for _, item := range page.Items {
		ids = append(ids, item.Summary.Attempt.RequestID)
	}
	sends, fault := s.terminalSendsFor(ctx, ids)
	if fault != nil {
		return nil, fault
	}
	return requestHistoryPageDocument(query, page, sends, now), nil
}

// requestHistoryPageDocument is native encode_history_page, and for a room
// encode_room_page's appended changePosition and changedSince.
func requestHistoryPageDocument(query storage.RequestHistoryQuery, page storage.RequestHistoryPage,
	sends map[core.RequestID]*core.TerminalSend, now uint64) orderedObject {
	items := make([]orderedObject, 0, len(page.Items))
	for _, item := range page.Items {
		items = append(items, historyRowDocument(item, sends[item.Summary.Attempt.RequestID], now, query.OriginatorID != nil || page.Room != nil))
	}
	timeField := "preparedAtMs"
	if query.OriginatorID != nil {
		timeField = "submittedAtMs"
	}
	doc := orderedObject{{"items", items}, {"nextBefore", historyCursorDocument(page.NextBefore, timeField)}}
	if room := page.Room; room != nil {
		doc.set("changePosition", "r1-"+roomHistoryTag(*query.RoomID)+"-"+strconv.FormatUint(room.Position, 16))
		if query.Since != nil {
			var changed any = "unknown"
			if room.ChangedSince != nil {
				changed = room.ChangedSince
			}
			doc.set("changedSince", changed)
		}
	}
	return doc
}

func historyRowDocument(item storage.RequestHistoryItem, send *core.TerminalSend, now uint64, includeResponsePreview bool) orderedObject {
	document := opsRequestSummaryDocument(item.Summary, send, now, item.Passthrough)
	document.set("preview", item.Preview)
	document.set("replyCount", item.ReplyCount)
	if includeResponsePreview {
		var preview any
		truncated := false
		if item.ResponsePrefix != nil {
			preview, truncated = output.RequestLinePreview(*item.ResponsePrefix, storage.RequestHistoryPreviewScalars)
			truncated = truncated || item.ResponsePrefixTruncated
		}
		document.set("responsePreview", preview)
		document.set("previewTruncated", truncated)
	}
	return document
}

func historyCursorDocument(cursor *storage.RequestHistoryBefore, timeField string) any {
	if cursor == nil {
		return nil
	}
	// Native cursors put the time field first.
	return orderedObject{{timeField, cursor.AtMs}, {"requestId", cursor.RequestID}}
}

// requestAnswersDocument is native encode_answers_page.
func requestAnswersDocument(page storage.RequestAnswersPage) orderedObject {
	items := make([]orderedObject, 0, len(page.Items))
	for _, item := range page.Items {
		answer := "final"
		if item.Turn {
			answer = "turn"
		}
		doc := orderedObject{
			{"requestId", item.RequestID}, {"kind", item.Kind},
			{"sender", opsRequestSender{item.Originator.Kind, item.Originator.IdentityID}}, {"recipientId", item.Recipient},
			{"answeredAtMs", item.AtMs}, {"answer", answer}, {"revision", item.Revision}, {"acknowledged", item.Acknowledged},
		}
		if item.ResponseSequence != nil {
			doc = append(doc, orderedField{"responseId", "rsp_" + strconv.FormatUint(*item.ResponseSequence, 10)})
		}
		items = append(items, doc)
	}
	return orderedObject{{"items", items}, {"nextBefore", historyCursorDocument(page.NextBefore, "answeredAtMs")}}
}
