package storage

import (
	"context"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const (
	responseTimelineRetentionMs = 7 * core.RetentionDayMs
	timelineTextLimit           = 16_384
	timelineAckLimit            = 50
)

var errTimelineEvidence = errors.New("invalid stored response timeline evidence")

type ResponseTimelineQuery struct {
	IdentityID     core.IdentityID
	Limit          uint64
	BeforeSequence *uint64
	NowMs          uint64
	// IncludeWaiting adds the messages that no turn has taken yet, and tells
	// for each message when it was sent and what became of it.
	IncludeWaiting bool
}

type ResponseTimelinePage struct {
	Entries          []ResponseTimelineEntry
	Responses        []core.RecentResponseItem
	NextBefore       *uint64
	OlderDropped     bool
	RememberedDriver *core.DriverName
}

type ResponseTimelineEntry struct {
	Sequence                  uint64
	Kind                      string
	InputBatchID              *string
	RequestID                 *core.RequestID
	ResponseSequence          *uint64
	Delivery                  string
	Failure                   *string
	Retained                  bool
	Sender                    *ResponseTimelineSender
	Body                      *ResponseTimelineBody
	Message                   *ResponseTimelineMessage
	Acknowledgements          []ResponseTimelineAck
	AcknowledgementsTruncated bool
}

// ResponseTimelineMessage is read with IncludeWaiting for a retained message.
type ResponseTimelineMessage struct {
	SentAtMs  uint64
	State     core.DeliveryView
	KeepReply string
}

type ResponseTimelineSender struct {
	IdentityID *core.IdentityID `json:"identityId,omitzero"`
	Name       *string          `json:"name,omitzero"`
}

type ResponseTimelineBody struct {
	Text          string
	OriginalBytes uint64
	Truncated     bool
}

type ResponseTimelineAck struct {
	IdentityID core.IdentityID `json:"identityId"`
	RequestID  core.RequestID  `json:"requestId"`
	Revision   uint64          `json:"revision"`
}

// ReadResponseTimeline observes capture order and retained evidence in a single read transaction.
func (s *Storage) ReadResponseTimeline(ctx context.Context, q ResponseTimelineQuery) (ResponseTimelinePage, error) {
	page := ResponseTimelinePage{}
	if !canonicalBindingID(string(q.IdentityID)) || q.Limit < 1 || q.Limit > recentResponsePageLimit ||
		!core.ValidJSSafeInteger(q.NowMs) || q.BeforeSequence != nil && (*q.BeforeSequence == 0 || !core.ValidJSSafeInteger(*q.BeforeSequence)) {
		return page, errInvalidRecentResponseQuery
	}
	upper := uint64(core.MaxJSSafeInteger)
	if q.BeforeSequence != nil {
		upper = *q.BeforeSequence
	}
	cutoff := q.NowMs - min(q.NowMs, responseTimelineRetentionMs)
	err := s.transact(ctx, true, func(r records) error {
		rows, err := scanRows(r, `SELECT e.sequence,e.batch_id,e.kind,e.request_id,e.source,e.delivery,e.response_sequence,e.failure
			FROM capture_entries e JOIN identities i ON i.id=e.identity_id AND i.retired_at_ms IS NULL
			WHERE e.identity_id=?1 AND e.sequence<?2 AND e.created_ms>?3
				AND (e.delivery!='pending' OR ?5 AND e.source='incoming' AND EXISTS(SELECT 1 FROM request_attempts a
					WHERE a.request_id=e.request_id AND a.retention_expires_at_ms>?6))
			ORDER BY e.sequence DESC LIMIT ?4`, scanResponseTimelineKey, q.IdentityID, upper, cutoff, q.Limit+1,
			q.IncludeWaiting, q.NowMs)
		if err != nil {
			return err
		}
		delivery := deliveryProjector{r: r, now: q.NowMs}
		if q.IncludeWaiting {
			if delivery.calendar, err = readDigestCalendar(r.one(digestCalendarSelection)); err != nil {
				return err
			}
		}
		if uint64(len(rows)) > q.Limit {
			rows = rows[:q.Limit]
			page.NextBefore = new(rows[len(rows)-1].Sequence)
		}
		slices.Reverse(rows)
		for _, row := range rows {
			entry, response, err := hydrateTimelineEntry(r, q, row)
			if err != nil {
				return err
			}
			if q.IncludeWaiting && entry.Kind == "input" && row.source == "incoming" {
				if entry.Message, err = readTimelineMessage(&delivery, *entry.RequestID); err != nil {
					return err
				}
			}
			page.Entries = append(page.Entries, entry)
			if response != nil {
				page.Responses = append(page.Responses, *response)
			}
		}
		if err := r.one(`SELECT EXISTS(SELECT 1 FROM capture_floor WHERE identity_id=?1
			UNION ALL SELECT 1 FROM capture_entries WHERE identity_id=?1 AND created_ms<=?2)`,
			q.IdentityID, cutoff).Scan(&page.OlderDropped); err != nil {
			return err
		}
		page.RememberedDriver, err = readRememberedDriver(r, q.IdentityID)
		return err
	})
	return page, err
}

type responseTimelineKey struct {
	ResponseTimelineEntry
	source string
}

func scanResponseTimelineKey(row scanner) (responseTimelineKey, error) {
	var key responseTimelineKey
	err := row.Scan(&key.Sequence, &key.InputBatchID, &key.Kind, &key.RequestID, &key.source,
		&key.Delivery, &key.ResponseSequence, &key.Failure)
	if err == nil && (!core.ValidJSSafeInteger(key.Sequence) || !validTimelineNatural(key.ResponseSequence) ||
		!validRecentText(key.InputBatchID) || !validRecentText(key.RequestID) || !validRecentText(key.Failure)) {
		err = errTimelineEvidence
	}
	return key, err
}

func hydrateTimelineEntry(r records, q ResponseTimelineQuery, key responseTimelineKey) (ResponseTimelineEntry, *core.RecentResponseItem, error) {
	entry := key.ResponseTimelineEntry
	var response *core.RecentResponseItem
	var err error
	switch entry.Kind {
	case "input":
		if entry.RequestID == nil {
			return entry, nil, errTimelineEvidence
		}
		entry.Sender, entry.Body, err = readTimelineInput(r, *entry.RequestID, key.source, q.NowMs)
		entry.Retained = entry.Body != nil
	case "reply":
		if entry.RequestID == nil {
			return entry, nil, errTimelineEvidence
		}
		entry.Body, err = readTimelineReply(r, *entry.RequestID, q.NowMs)
		entry.Retained = entry.Body != nil
	case "final":
		if entry.ResponseSequence == nil {
			return entry, nil, errTimelineEvidence
		}
		response, err = readTimelineFinal(r, q, *entry.ResponseSequence)
		entry.Retained = response != nil
	case "failure":
	default:
		return entry, nil, errTimelineEvidence
	}
	if err == nil && (entry.Kind == "final" || entry.Kind == "reply") {
		entry.Acknowledgements, err = scanRows(r, `SELECT k.identity_id,k.request_id,k.revision
			FROM capture_acknowledgements k JOIN request_attempts a ON a.request_id=k.request_id AND a.retention_expires_at_ms>?2
			WHERE k.entry_sequence=?1 ORDER BY k.request_id LIMIT ?3`, scanTimelineAck, entry.Sequence, q.NowMs, timelineAckLimit+1)
		if len(entry.Acknowledgements) > timelineAckLimit {
			entry.AcknowledgementsTruncated = true
			entry.Acknowledgements = entry.Acknowledgements[:timelineAckLimit]
		}
	}
	return entry, response, err
}

func readTimelineInput(r records, id core.RequestID, source string, now uint64) (*ResponseTimelineSender, *ResponseTimelineBody, error) {
	var sender ResponseTimelineSender
	var text *string
	var original *uint64
	err := r.one(`SELECT
		CASE WHEN ?2='incoming' THEN a.originator_identity_id ELSE a.recipient_identity_id END,
		CASE WHEN ?2='incoming' THEN (SELECT name FROM identities WHERE id=a.originator_identity_id)
			ELSE (SELECT name FROM identities WHERE id=a.recipient_identity_id) END,
		CASE WHEN ?2='incoming' AND a.message_expires_at_ms>?3 THEN a.message_text
			WHEN ?2='result' AND f.response_expires_at_ms>?3 THEN f.body END,
		CASE WHEN ?2='incoming' THEN a.message_bytes ELSE f.body_bytes END
		FROM request_attempts a LEFT JOIN request_responses f ON f.request_id=a.request_id
		WHERE a.request_id=?1 AND a.retention_expires_at_ms>?3`, id, source, now).
		Scan(&sender.IdentityID, &sender.Name, &text, &original)
	if isNoRows(err) {
		return &sender, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	if !validRecentText(sender.IdentityID) || !validRecentText(sender.Name) {
		return nil, nil, errTimelineEvidence
	}
	body, err := timelineBody(text, original)
	return &sender, body, err
}

func readTimelineMessage(d *deliveryProjector, id core.RequestID) (*ResponseTimelineMessage, error) {
	attempt, err := d.r.Requests().FindByID(id)
	if err != nil || attempt == nil || d.now >= attempt.RetentionExpiresAtMs {
		return nil, err
	}
	message := ResponseTimelineMessage{SentAtMs: attempt.PreparedAtMs}
	if message.State, err = d.project(*attempt); err != nil {
		return nil, err
	}
	err = d.r.one("SELECT "+keepReplyStateSQL("?2", "(?2-?3)")+" FROM request_attempts a"+historyResponseJoinSQL+
		" WHERE a.request_id=?1", id, d.now, core.ResponseAcceptanceWindowMs).Scan(&message.KeepReply)
	return &message, err
}

func readTimelineReply(r records, id core.RequestID, now uint64) (*ResponseTimelineBody, error) {
	var text string
	var original uint64
	err := r.one("SELECT body,body_bytes FROM request_responses WHERE request_id=? AND response_expires_at_ms>?", id, now).
		Scan(&text, &original)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return timelineBody(&text, &original)
}

func readTimelineFinal(r records, q ResponseTimelineQuery, sequence uint64) (*core.RecentResponseItem, error) {
	item, err := scanRecentResponse(r.one("SELECT "+recentResponseColumns+`
		FROM recent_responses r WHERE r.identity_id=?1 AND r.sequence=?3 AND r.ordinary_dropped=0 AND r.expires_ms>?2`,
		q.IdentityID, q.NowMs, sequence))
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !core.ValidJSSafeInteger(item.EndedMs) || !core.ValidJSSafeInteger(item.OriginalBytes) {
		return nil, errTimelineEvidence
	}
	return &item, nil
}

func timelineBody(text *string, original *uint64) (*ResponseTimelineBody, error) {
	if !validTimelineNatural(original) || !validRecentText(text) {
		return nil, errTimelineEvidence
	}
	if text == nil {
		return nil, nil
	}
	bytes := uint64(len(*text))
	if original != nil {
		bytes = *original
	}
	bound := min(len(*text), timelineTextLimit)
	for bound < len(*text) && !utf8.RuneStart((*text)[bound]) {
		bound--
	}
	kept := *text
	if bound < len(kept) {
		kept = strings.Clone(kept[:bound])
	}
	return &ResponseTimelineBody{Text: kept, OriginalBytes: bytes, Truncated: uint64(bound) < bytes}, nil
}

func validTimelineNatural(value *uint64) bool {
	return value == nil || core.ValidJSSafeInteger(*value)
}

func scanTimelineAck(row scanner) (ResponseTimelineAck, error) {
	var ack ResponseTimelineAck
	err := row.Scan(&ack.IdentityID, &ack.RequestID, &ack.Revision)
	if err == nil && (!core.ValidJSSafeInteger(ack.Revision) ||
		!utf8.ValidString(string(ack.IdentityID)) || !utf8.ValidString(string(ack.RequestID))) {
		err = errTimelineEvidence
	}
	return ack, err
}
