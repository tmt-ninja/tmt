package storage

import (
	"context"
	"encoding/json/v2"
	"errors"
	"slices"
	"strconv"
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
	CreatedMs                 uint64
	Retained                  bool
	Sender                    *ResponseTimelineSender
	Body                      *ResponseTimelineBody
	Message                   *ResponseTimelineMessage
	Job                       *ResponseTimelineJob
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

// ResponseTimelineJob is the job that sent a message, as it is named now.
type ResponseTimelineJob struct {
	DisplayID string  `json:"displayId"`
	Title     *string `json:"title,omitzero"`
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
		rows, err := scanRows(r, `SELECT sequence,batch_id,kind,request_id,source,delivery,response_sequence,failure,created_ms
			FROM capture_entries JOIN identities i ON i.id=identity_id AND i.retired_at_ms IS NULL
			WHERE identity_id=?1 AND sequence<?2
				AND (delivery!='pending' AND created_ms>?3 OR ?5 AND `+messageStillWaits("?6")+`)
			ORDER BY sequence DESC LIMIT ?4`, scanResponseTimelineKey, q.IdentityID, upper, cutoff, q.Limit+1,
			q.IncludeWaiting, q.NowMs)
		if err != nil {
			return err
		}
		if uint64(len(rows)) > q.Limit {
			rows = rows[:q.Limit]
			page.NextBefore = new(rows[len(rows)-1].Sequence)
		}
		slices.Reverse(rows)
		var messages map[core.RequestID]*ResponseTimelineMessage
		if q.IncludeWaiting {
			delivery := deliveryProjector{r: r, now: q.NowMs}
			if delivery.calendar, err = readDigestCalendar(r.one(digestCalendarSelection)); err != nil {
				return err
			}
			if messages, err = readTimelineMessages(&delivery, rows); err != nil {
				return err
			}
		}
		jobs, err := readTimelineJobs(r, rows)
		if err != nil {
			return err
		}
		for _, row := range rows {
			entry, response, err := hydrateTimelineEntry(r, q, row)
			if err != nil {
				return err
			}
			if entry.Kind == "input" && row.source == "incoming" {
				entry.Message, entry.Job = messages[*entry.RequestID], jobs[*entry.RequestID]
			}
			page.Entries = append(page.Entries, entry)
			if response != nil {
				page.Responses = append(page.Responses, *response)
			}
		}
		if err := r.one(`SELECT EXISTS(SELECT 1 FROM capture_floor WHERE identity_id=?1
			UNION ALL SELECT 1 FROM capture_entries WHERE identity_id=?1 AND created_ms<=?2
				AND NOT `+messageStillWaits("?3")+`)`, q.IdentityID, cutoff, q.NowMs).Scan(&page.OlderDropped); err != nil {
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
		&key.Delivery, &key.ResponseSequence, &key.Failure, &key.CreatedMs)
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

func timelineMessageIDs(keys []responseTimelineKey) []core.RequestID {
	var ids []core.RequestID
	for _, key := range keys {
		if key.Kind == "input" && key.source == "incoming" && key.RequestID != nil {
			ids = append(ids, *key.RequestID)
		}
	}
	return ids
}

// timelineCheckMs is more than a check takes from its run row to its message.
const timelineCheckMs = 5 * 60 * 1000

// readTimelineJobs names the jobs that sent messages of this page, in one read
// for the page and only when automation sent one. A run and its message have
// the same time, so the read goes back over the newest runs by their primary
// key, as far as the page's oldest such message, and decodes a receipt only
// where the times agree. The receipt then has to name the request.
func readTimelineJobs(r records, keys []responseTimelineKey) (map[core.RequestID]*ResponseTimelineJob, error) {
	encoded, err := json.Marshal(timelineMessageIDs(keys))
	if err != nil {
		return nil, err
	}
	const sent = `FROM request_attempts WHERE origin='automation' AND request_id IN (SELECT value FROM json_each(?1))`
	var oldest *int64
	if err := r.one("SELECT MIN(prepared_at_ms) "+sent, string(encoded)).Scan(&oldest); err != nil || oldest == nil {
		return nil, err
	}
	jobs := map[core.RequestID]*ResponseTimelineJob{}
	_, err = scanRows(r, `WITH sent AS MATERIALIZED (SELECT request_id,prepared_at_ms `+sent+`)
		SELECT s.request_id,j.number,j.title FROM orchestration_job_runs n
		CROSS JOIN sent s ON s.prepared_at_ms=COALESCE(n.finished_ms,n.recorded_ms)
		CROSS JOIN office_dispatch_operations o ON o.operation_id=n.operation_id
		CROSS JOIN orchestration_jobs j ON j.id=n.job_id AND j.removed=0
		WHERE n.id>COALESCE((SELECT id FROM orchestration_job_runs WHERE recorded_ms<?2 ORDER BY id DESC LIMIT 1),0)
			AND EXISTS(SELECT 1 FROM json_each(CASE WHEN json_valid(o.receipt) THEN o.receipt ELSE '{}' END,'$.items')
				WHERE json_extract(value,'$.requestId')=s.request_id)`,
		func(row scanner) (struct{}, error) {
			var id core.RequestID
			var number uint64
			var job ResponseTimelineJob
			err := row.Scan(&id, &number, &job.Title)
			job.DisplayID = "j" + strconv.FormatUint(number, 10)
			jobs[id] = &job
			return struct{}{}, err
		}, string(encoded), *oldest-timelineCheckMs)
	return jobs, err
}

// readTimelineMessages reads a page's messages together, in two reads for
// the page and then only what each of them has.
func readTimelineMessages(d *deliveryProjector, keys []responseTimelineKey) (map[core.RequestID]*ResponseTimelineMessage, error) {
	ids := timelineMessageIDs(keys)
	encoded, err := json.Marshal(ids)
	if err != nil || len(ids) == 0 {
		return nil, err
	}
	attempts, err := scanRows(d.r, "SELECT "+attemptColumns+` FROM request_attempts
		WHERE request_id IN (SELECT value FROM json_each(?1)) AND retention_expires_at_ms>?2`,
		func(row scanner) (*core.RequestAttempt, error) { return readAttempt(row) }, string(encoded), d.now)
	if err != nil {
		return nil, err
	}
	messages := make(map[core.RequestID]*ResponseTimelineMessage, len(attempts))
	for _, attempt := range attempts {
		messages[attempt.RequestID] = &ResponseTimelineMessage{SentAtMs: attempt.PreparedAtMs}
	}
	d.page = make(map[core.RequestID]deliveryRows, len(attempts))
	if _, err := scanRows(d.r, `SELECT a.request_id,a.wake_state,a.receipt_deadline_ms,
			EXISTS(SELECT 1 FROM request_passthrough p WHERE p.request_id=a.request_id),
			EXISTS(SELECT 1 FROM request_turns t WHERE t.request_id=a.request_id),
			EXISTS(SELECT 1 FROM orchestration_talk_holds h WHERE h.request_id=a.request_id),
			EXISTS(SELECT 1 FROM request_delivery_policies y WHERE y.request_id=a.request_id AND NOT (y.automatic AND y.mode='request')),
			EXISTS(SELECT 1 FROM focus_items i WHERE i.identity_id=a.recipient_identity_id AND i.request_id=a.request_id AND i.source='incoming'),
			`+keepReplyStateSQL("?2", "(?2-?3)")+" FROM request_attempts a"+historyResponseJoinSQL+`
		WHERE a.request_id IN (SELECT value FROM json_each(?1)) AND a.retention_expires_at_ms>?2`,
		func(row scanner) (struct{}, error) {
			var id core.RequestID
			var rows deliveryRows
			var keep string
			if err := row.Scan(&id, &rows.wake.state, &rows.wake.deadline, &rows.passthrough, &rows.turn, &rows.talkHeld, &rows.special, &rows.held, &keep); err != nil {
				return struct{}{}, err
			}
			if !rows.wake.state.Valid() || messages[id] == nil {
				return struct{}{}, requestState()
			}
			d.page[id], messages[id].KeepReply = rows, keep
			return struct{}{}, nil
		}, string(encoded), d.now, core.ResponseAcceptanceWindowMs); err != nil {
		return nil, err
	}
	for _, attempt := range attempts {
		if messages[attempt.RequestID].State, err = d.project(*attempt); err != nil {
			return nil, err
		}
	}
	return messages, nil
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
