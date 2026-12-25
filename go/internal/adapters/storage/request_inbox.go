package storage

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const (
	defaultExchangeLimit = 50
	maxExchangeLimit     = 200
	previewScalars       = 160
)

func (s *RequestService) Inbox(ctx context.Context, q core.InboxQuery) (core.InboxPage, error) {
	limit := q.Limit
	if limit == 0 {
		limit = defaultExchangeLimit
	}
	if q.Recipient == "" || limit > maxExchangeLimit || (q.Originator != nil && *q.Originator == "") {
		return core.InboxPage{}, requestFailure("ANSWER_INPUT_INVALID", "Invalid inbox limit or originator.", 1)
	}
	calendar, err := s.store.loadDigestCalendar(ctx)
	if err != nil {
		return core.InboxPage{}, err
	}
	var page core.InboxPage
	err = s.transact(ctx, true, func(r records, now uint64) error {
		items, err := openRequests(r, q.Recipient, q.Originator, limit+1, now)
		if err != nil {
			return err
		}
		page.More = len(items) > int(limit)
		page.Items = items[:min(len(items), int(limit))]
		announced, err := announcements(r, q.Recipient, q.Originator, limit+1, now)
		if err != nil {
			return err
		}
		page.MoreAnnouncements = len(announced) > int(limit)
		page.Announcements = announced[:min(len(announced), int(limit))]
		delivery := deliveryProjector{r: r, now: now, calendar: calendar}
		if err := delivery.projectInbox(page.Items); err != nil {
			return err
		}
		return delivery.projectInbox(page.Announcements)
	})
	return page, err
}

// Only hydrate the displayed page. The lookahead and terminal sends do
// not participate in delivery validation. Each join is unique per request.
func (p *deliveryProjector) projectInbox(items []core.InboxItem) error {
	if len(items) == 0 {
		return nil
	}
	ids := make([]core.RequestID, len(items))
	for i := range items {
		ids[i] = items[i].RequestID
	}
	data, err := json.Marshal(ids)
	if err != nil {
		return err
	}
	rows, err := p.r.query(`SELECT a.*, x.state,coalesce(x.delivered_at_ms,0),x.bound_at_ms,coalesce(x.folded,0),x.reply_refusal,
		t.started_ms,t.ended_ms,EXISTS(SELECT 1 FROM orchestration_talk_holds h WHERE h.request_id=a.request_id),
		i.created_at_ms,c.state,c.opportunity,c.confirmed_at_ms
		FROM json_each(?) ids CROSS JOIN (SELECT `+attemptColumns+`,wake_state,receipt_deadline_ms FROM request_attempts) a
		ON a.request_id=ids.value
		LEFT JOIN request_passthrough x ON x.request_id=a.request_id
		LEFT JOIN request_turns t ON t.request_id=a.request_id
		LEFT JOIN focus_items i ON i.identity_id=a.recipient_identity_id AND i.request_id=a.request_id AND i.source='incoming'
		LEFT JOIN focus_checklists c ON c.id=i.checklist_id
		ORDER BY ids.key`, string(data))
	if err != nil {
		return err
	}
	defer rows.Close()
	for i := range items {
		if !rows.Next() {
			if err := rows.Err(); err != nil {
				return err
			}
			return errDeliveryEvidence
		}
		if err := p.readInboxDelivery(rows, &items[i]); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (p *deliveryProjector) readInboxDelivery(row scanner, item *core.InboxItem) error {
	var facts core.DeliveryFacts
	var wake requestWake
	var answer, refusal *string
	var delivered uint64
	var folded bool
	var bound, ended, since, confirmed *uint64
	var state *core.DigestState
	var opportunity *core.DigestOpportunity
	attempt, err := readAttempt(row, &wake.state, &wake.deadline, &answer, &delivered, &bound, &folded, &refusal,
		&facts.TurnStartedMs, &ended, &facts.TalkHeld, &since, &state, &opportunity, &confirmed)
	if err != nil {
		return err
	}
	if attempt.RequestID != item.RequestID || attempt.Recipient == nil {
		return errDeliveryEvidence
	}
	facts.Attempt = *attempt
	item.RoomID = attempt.RoomID
	if answer != nil {
		if *answer, err = p.heldTurnState(item.RequestID, *answer, bound); err != nil {
			return err
		}
		facts.Answer, err = deliveryAnswer(*answer, delivered, bound, folded, refusal, p.now)
		if err != nil {
			return err
		}
	}
	if facts.Answer == core.DeliveryNoAnswer || facts.Answer == core.DeliveryNoTurnStarted {
		if !wake.state.Valid() {
			return requestState()
		}
		facts.Wake = wake.observed(p.now)
		facts.TurnEnded = ended != nil
		if since != nil {
			facts.Hold, facts.HeldAtMs, err = deliveryHold(*since, state, opportunity, confirmed)
			if err != nil {
				return err
			}
		}
	}
	item.MessageState, err = p.projectFacts(facts)
	return err
}

// openRequestRule selects the requests that still admit a reply from identity
// ?1, optionally from originator ?2, at ?3 with ?4 the acceptance window floor.
const openRequestRule = `recipient_identity_id = ?1 AND (?2 IS NULL OR originator_identity_id = ?2)
			AND request_kind = 'request' AND response_submitted_at_ms IS NULL AND withdrawn_at_ms IS NULL
			AND status IN ('sending', 'sent', 'queued', 'uncertain') AND retention_expires_at_ms > ?3
			AND (expires_at_ms > ?3 OR prepared_at_ms > ?4)
			AND NOT EXISTS (SELECT 1 FROM request_delivery_policies p
				WHERE p.request_id = request_attempts.request_id AND p.mode = 'passthrough')`

// unreadAnnouncements are the announcements that identity ?1 has not acknowledged
// at ?2. The index skips everything at or below the bulk acknowledgment, so the
// cost follows the identity's unacknowledged items, not the whole history.
const unreadAnnouncements = `request_attempts a INDEXED BY request_attempts_recipient_attention
		WHERE a.recipient_identity_id = ?1 AND a.route_kind = 'inbox' AND a.status = 'queued'
			AND a.recipient_attention_revision > COALESCE((SELECT acknowledged_through
				FROM request_recipient_attention_identities WHERE identity_id = ?1), 0)
			AND a.recipient_attention_acknowledged_revision < a.recipient_attention_revision
			AND a.request_kind = 'announcement' AND a.withdrawn_at_ms IS NULL AND a.retention_expires_at_ms > ?2`

const contextOpenRequests = 3

// contextOpen reads the reminder of unanswered requests. A terminal send is
// answered only by a person's decision, so it is never a reminder.
func contextOpen(r records, id core.IdentityID, now uint64, out *core.CallerContextSnapshot) error {
	const rule = openRequestRule + ` AND NOT EXISTS (SELECT 1 FROM terminal_sends s WHERE s.request_id = request_attempts.request_id)`
	floor := now - min(now, core.ResponseAcceptanceWindowMs)
	const captured = `EXISTS (SELECT 1 FROM request_passthrough c WHERE c.request_id = request_attempts.request_id
		AND c.records_reply = 1 AND c.state IN ('pending', 'bound'))`
	if err := r.one("SELECT COUNT(*),COALESCE(SUM("+captured+"),0) FROM request_attempts WHERE "+rule, id, nil, now, floor).Scan(&out.Open, &out.OpenCaptured); err != nil || out.Open == 0 {
		return err
	}
	// A request Digest still holds was never shown, so only the count names it.
	const shown = rule + ` AND NOT EXISTS (SELECT 1 FROM focus_items i WHERE i.request_id = request_attempts.request_id
		AND i.source = 'incoming' AND i.checklist_id IS NULL)`
	open, err := scanRows(r, "SELECT request_id,"+captured+" FROM request_attempts WHERE "+shown+" ORDER BY prepared_at_ms, request_id LIMIT ?5",
		func(row scanner) (core.OpenRequest, error) {
			var request core.OpenRequest
			err := row.Scan(&request.RequestID, &request.Captured)
			return request, err
		}, id, nil, now, floor, contextOpenRequests)
	if err != nil {
		return err
	}
	for _, request := range open {
		item := core.DigestItem{RequestID: request.RequestID, Source: core.DigestSourceIncoming}
		if err := hydrateDigestItem(r, &item, now); err != nil {
			return err
		}
		request.Sender, request.Prompt = item.SenderName, item.Prompt
		if item.Reply != nil {
			request.Receipt = item.Reply.Receipt
		}
		out.OldestOpen = append(out.OldestOpen, request)
	}
	return nil
}

func openRequests(r records, recipient core.IdentityID, originator *core.IdentityID, limit, now uint64) ([]core.InboxItem, error) {
	windowStart := now - min(now, core.ResponseAcceptanceWindowMs)
	rows, err := r.query(`SELECT request_id,COALESCE((SELECT remote_device FROM request_delivery_policies WHERE request_id=request_attempts.request_id),''), originator_kind, originator_identity_id, prepared_at_ms, status,
			CASE WHEN message_expires_at_ms > ?3 THEN substr(CAST(message_text AS BLOB), 1, ?6) ELSE NULL END,
			EXISTS (SELECT 1 FROM terminal_sends s WHERE s.request_id = request_attempts.request_id)
		FROM request_attempts
		WHERE `+openRequestRule+`
		ORDER BY prepared_at_ms, request_id LIMIT ?5`, recipient, originator, now, windowStart, limit, previewScalars*utf8.UTFMax)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []core.InboxItem{}
	for rows.Next() {
		var item core.InboxItem
		var preview []byte
		var terminalSend bool
		if err := rows.Scan(&item.RequestID, &item.RemoteDevice, &item.Originator.Kind, &item.Originator.IdentityID,
			&item.PreparedAtMs, &item.Delivery, &preview, &terminalSend); err != nil {
			return nil, err
		}
		// Native applies answer eligibility after the storage limit.
		if terminalSend {
			continue
		}
		if preview != nil {
			text := trimPreview(string(preview))
			item.Preview = &text
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func announcements(r records, recipient core.IdentityID, originator *core.IdentityID, limit, now uint64) ([]core.InboxItem, error) {
	return scanRows(r, `SELECT a.request_id, COALESCE((SELECT remote_device FROM request_delivery_policies WHERE request_id = a.request_id), ''),
			a.originator_kind, a.originator_identity_id, a.prepared_at_ms, a.status, a.recipient_attention_revision,
			CASE WHEN a.message_expires_at_ms > ?2 THEN substr(CAST(a.message_text AS BLOB), 1, ?5) ELSE NULL END
		FROM `+unreadAnnouncements+` AND (?3 IS NULL OR a.originator_identity_id = ?3)
		ORDER BY a.recipient_attention_revision, a.request_id LIMIT ?4`,
		func(row scanner) (core.InboxItem, error) {
			var item core.InboxItem
			var preview []byte
			err := row.Scan(&item.RequestID, &item.RemoteDevice, &item.Originator.Kind, &item.Originator.IdentityID,
				&item.PreparedAtMs, &item.Delivery, &item.Revision, &preview)
			if preview != nil {
				text := trimPreview(string(preview))
				item.Preview = &text
			}
			return item, err
		}, recipient, now, originator, limit, previewScalars*utf8.UTFMax)
}

func trimPreview(text string) string {
	count := 0
	for offset, char := range text {
		if count == previewScalars || (char == utf8.RuneError && !utf8.FullRuneInString(text[offset:])) {
			return text[:offset]
		}
		count++
	}
	return text
}

func (s *RequestService) Answer(ctx context.Context, in core.AnswerRequest) (core.AnswerResult, error) {
	result, _, err := s.answerWithHint(ctx, in, nil, false)
	return result, err
}

func (s *RequestService) AnswerWithHint(ctx context.Context, in core.AnswerRequest, gone *core.GoneWaiter) (core.AnswerResult, *core.OriginatorHint, error) {
	if in.RequestID == nil {
		gone = nil
	}
	return s.answerWithHint(ctx, in, gone, true)
}

func (s *RequestService) answerWithHint(ctx context.Context, in core.AnswerRequest, gone *core.GoneWaiter, claim bool) (core.AnswerResult, *core.OriginatorHint, error) {
	if err := validateAnswerSelection(in); err != nil {
		return core.AnswerResult{}, nil, err
	}
	if err := validateResponseInput("answer", in.Body); err != nil {
		return core.AnswerResult{}, nil, err
	}
	notice, err := s.responseNotice(ctx, gone, claim)
	if err != nil {
		return core.AnswerResult{}, nil, err
	}
	var result core.AnswerResult
	var hint *core.OriginatorHint
	err = s.transact(ctx, false, func(r records, now uint64) error {
		attempt, err := selectAnswer(r, in, now)
		if err != nil {
			return err
		}
		id := attempt.RequestID
		proof, err := core.DecodeReceipt(core.EncodeReceipt(id, attempt.AttemptID, attempt.Route), id)
		if err != nil {
			return err
		}
		final, claimed, err := acceptResponse(r, id, in.Body, proof, now, notice)
		if err != nil {
			return err
		}
		hint = claimed
		result = core.AnswerResult{Final: final, Originator: attempt.Originator}
		return nil
	})
	if err != nil {
		return core.AnswerResult{}, nil, err
	}
	return result, hint, nil
}

func (s *RequestService) ResolveAnswerNoticeTarget(ctx context.Context, in core.AnswerRequest) (core.RequestID, error) {
	if err := validateAnswerSelection(in); err != nil {
		return "", err
	}
	var id core.RequestID
	err := s.transact(ctx, true, func(r records, now uint64) error {
		attempt, err := selectAnswer(r, in, now)
		if err == nil {
			id = attempt.RequestID
		}
		return err
	})
	return id, err
}

func validateAnswerSelection(in core.AnswerRequest) error {
	if in.Recipient == "" || (in.Originator != nil && *in.Originator == "") || (in.RequestID != nil && *in.RequestID == "") {
		return requestFailure("ANSWER_INPUT_INVALID", "Identifiers must be non-empty.", 1)
	}
	if in.Originator == nil && in.RequestID == nil {
		return requestFailure("ANSWER_INPUT_INVALID", "Name the originator or the request to answer.", 1)
	}
	return nil
}

func selectAnswer(r records, in core.AnswerRequest, now uint64) (*core.RequestAttempt, error) {
	var label string
	if in.Originator != nil {
		identity, err := (identityRows{r}).FindByID(*in.Originator)
		if err != nil {
			return nil, err
		}
		label = string(*in.Originator)
		if identity != nil {
			label = identity.CanonicalName
		}
	}
	var id core.RequestID
	if in.RequestID != nil {
		id = *in.RequestID
	} else {
		open, err := openRequests(r, in.Recipient, in.Originator, defaultExchangeLimit, now)
		if err != nil {
			return nil, err
		}
		switch len(open) {
		case 0:
			f := requestFailure("ANSWER_NOT_WAITING", fmt.Sprintf("%s is not waiting on you for a response.", label), 3)
			f.Suggestion = "tmt inbox"
			return nil, f
		case 1:
			id = open[0].RequestID
		default:
			var message strings.Builder
			fmt.Fprintf(&message, "%s is waiting on you for %d requests; nothing was sent.", label, len(open))
			for _, item := range open {
				preview := "(prompt no longer retained)"
				if item.Preview != nil && *item.Preview != "" {
					preview, _, _ = strings.Cut(*item.Preview, "\n")
					preview = strings.TrimSuffix(preview, "\r")
				}
				fmt.Fprintf(&message, "\n  %s  %s", item.RequestID, preview)
			}
			f := requestFailure("ANSWER_AMBIGUOUS", message.String(), 1)
			f.Suggestion = "choose one with --request <request-id>"
			return nil, f
		}
	}
	attempt, err := (requestRows{r}).FindByID(id)
	if err != nil {
		return nil, err
	}
	if attempt == nil || now >= attempt.RetentionExpiresAtMs || !matchesIdentity(attempt.Recipient, in.Recipient) ||
		(in.Originator != nil && !matchesIdentity(attempt.Originator.IdentityID, *in.Originator)) {
		message := "That request is not addressed to you."
		if label != "" {
			message = fmt.Sprintf("That request is not one %s sent you.", label)
		}
		return nil, requestFailure("X_NOT_FOUND", message, 3)
	}
	return attempt, nil
}

func matchesIdentity(identity *core.IdentityID, expected core.IdentityID) bool {
	return identity != nil && *identity == expected
}
