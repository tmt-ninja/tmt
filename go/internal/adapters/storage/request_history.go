package storage

import (
	"context"
	"errors"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.RequestHistoryReader = (*Storage)(nil)

var errRequestHistoryEvidence = errors.New("invalid stored request history evidence")

func (s *Storage) ReadRequestHistoryDetail(ctx context.Context, id core.RequestID, nowMs uint64) (*core.RequestHistoryDetail, error) {
	if id == "" || !safeTime(nowMs) {
		return nil, requestFailure("REQUEST_INPUT_INVALID", "Invalid request ID or observation clock.", 1)
	}
	var detail *core.RequestHistoryDetail
	err := s.transact(ctx, true, func(r records) error {
		attempt, err := r.Requests().FindByID(id)
		if err != nil || attempt == nil || nowMs >= attempt.RetentionExpiresAtMs {
			return err
		}
		calendar, err := readDigestCalendar(r.one(digestCalendarSelection))
		if err != nil {
			return err
		}
		delivery := deliveryProjector{r: r, now: nowMs, calendar: calendar}
		summary, err := projectRequestHistorySummary(&delivery, *attempt)
		if err != nil {
			return err
		}
		if err := readRetainedFinalBody(r, id, &summary.Final); err != nil {
			return err
		}
		if summary.Final.Response != nil && !utf8.ValidString(*summary.Final.Response) {
			return errRequestHistoryEvidence
		}
		detail = &core.RequestHistoryDetail{OrchJobRequest: *summary}
		detail.Prompt, detail.KeepReply, err = readHistoryPrompt(r, id, nowMs)
		if err != nil {
			return err
		}
		if summary.Mode == string(core.RequestDeliveryPassthrough) {
			detail.Passthrough, err = delivery.readHistoryPassthrough(id)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return detail, nil
}

func readHistoryPrompt(r records, id core.RequestID, now uint64) (core.RequestHistoryPrompt, bool, error) {
	var prompt core.RequestHistoryPrompt
	var keep, valid bool
	err := r.one(`SELECT message_expires_at_ms,
		CASE WHEN message_expires_at_ms>?2 THEN message_text END,
		CASE WHEN message_expires_at_ms>?2 THEN message_bytes END,
		keep_reply=1,(message_text IS NULL)=(message_bytes IS NULL)
			AND (message_text IS NULL OR message_expires_at_ms IS NOT NULL)
		FROM request_attempts WHERE request_id=?1`, id, now).
		Scan(&prompt.ExpiresAtMs, &prompt.Message, &prompt.MessageBytes, &keep, &valid)
	if err != nil {
		return prompt, false, err
	}
	if !valid || prompt.Message != nil && !utf8.ValidString(*prompt.Message) {
		return prompt, false, errRequestHistoryEvidence
	}
	switch {
	case prompt.ExpiresAtMs == nil:
		prompt.Status = core.RequestHistoryPromptUnavailable
	case prompt.Message == nil:
		prompt.Status = core.RequestHistoryPromptExpired
	default:
		prompt.Status = core.RequestHistoryPromptRetained
	}
	return prompt, keep, nil
}

func (p *deliveryProjector) readHistoryPassthrough(id core.RequestID) (*core.RequestHistoryPassthrough, error) {
	var capture core.RequestHistoryPassthrough
	var text, provider *string
	var truncated *bool
	var ended, sequence *uint64
	err := p.r.one(`SELECT p.state,p.delivered_at_ms,p.bound_at_ms,p.settled_at_ms,p.folded,
		(SELECT batch_id FROM capture_entries e WHERE e.kind='input' AND e.source='incoming' AND e.request_id=p.request_id LIMIT 1),
		p.answer_text,p.answer_provider,p.answer_truncated,p.answer_ended_ms,p.answer_response
		FROM request_passthrough p WHERE p.request_id=?`, id).Scan(
		&capture.State, &capture.DeliveredAtMs, &capture.BoundAtMs, &capture.SettledAtMs,
		&capture.Folded, &capture.InputBatchID, &text, &provider, &truncated, &ended, &sequence)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !capture.State.Valid() {
		return nil, errRequestHistoryEvidence
	}
	if text != nil {
		if !utf8.ValidString(*text) || provider == nil || truncated == nil || ended == nil {
			return nil, errRequestHistoryEvidence
		}
		capture.Answer = &core.RequestHistoryPassthroughAnswer{
			Text: *text, Provider: *provider, Truncated: *truncated, EndedMs: *ended, ResponseSequence: sequence,
		}
	}

	if capture.State == core.RequestHistoryPassthroughNoAnswer && capture.BoundAtMs != nil {
		held, answer, err := p.readHeldTurn(id)
		switch {
		case err != nil:
			return nil, err
		case answer != nil:
			capture.State, capture.Answer = core.RequestHistoryPassthroughAnswered, answer
		case held:
			capture.State, capture.SettledAtMs = core.RequestHistoryPassthroughBound, nil
		}
	}

	// Native PassthroughCapture::state_at projects expiry without settling a row.
	switch capture.State {
	case core.RequestHistoryPassthroughPending:
		if p.now-min(p.now, capture.DeliveredAtMs) > core.DeliveryBindWindowMs {
			capture.State = core.RequestHistoryPassthroughNoAnswer
		}
	case core.RequestHistoryPassthroughBound:
		if capture.BoundAtMs == nil || p.now-min(p.now, *capture.BoundAtMs) > core.DeliveryTurnWindowMs {
			capture.State = core.RequestHistoryPassthroughNoAnswer
		}
	}
	return &capture, nil
}
