package storage

import (
	"context"
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func (s *RequestService) SubmitResponse(ctx context.Context, in core.SubmitResponse) (core.FinalResponse, error) {
	final, _, err := s.submitResponseWithHint(ctx, in, nil, false, false)
	return final, err
}

func (s *RequestService) SubmitResponseWithHint(ctx context.Context, in core.SubmitResponse, gone *core.GoneWaiter) (core.FinalResponse, *core.OriginatorHint, error) {
	return s.submitResponseWithHint(ctx, in, gone, true, false)
}

func (s *RequestService) SubmitQuietResponseWithHint(ctx context.Context, in core.SubmitResponse, gone *core.GoneWaiter) (core.FinalResponse, *core.OriginatorHint, error) {
	return s.submitResponseWithHint(ctx, in, gone, true, true)
}

func (s *RequestService) submitResponseWithHint(ctx context.Context, in core.SubmitResponse, gone *core.GoneWaiter, claim, quiet bool) (core.FinalResponse, *core.OriginatorHint, error) {
	proof, err := core.DecodeReceipt(in.Receipt, in.RequestID)
	if err != nil {
		return core.FinalResponse{}, nil, err
	}
	if err := validateResponseInput(in.RequestID, in.Body); err != nil {
		return core.FinalResponse{}, nil, err
	}
	notice, err := s.responseNotice(ctx, gone, claim)
	if err != nil {
		return core.FinalResponse{}, nil, err
	}
	if notice != nil {
		notice.quiet = quiet
	}
	var final core.FinalResponse
	var hint *core.OriginatorHint
	err = s.transact(ctx, false, func(r records, now uint64) error {
		var err error
		final, hint, err = acceptResponse(r, in.RequestID, in.Body, proof, now, notice)
		return err
	})
	if err != nil {
		return core.FinalResponse{}, nil, err
	}
	return final, hint, nil
}

func validateResponseInput(id core.RequestID, body string) error {
	if id == "" {
		return requestFailure("RESPONSE_INPUT_INVALID", "Response input is invalid.", 1)
	}
	if !core.ValidExchangeText(body) {
		return requestFailure("RESPONSE_INPUT_TOO_LARGE", "Response body exceeds the UTF-8 byte limit.", 1)
	}
	return nil
}

func acceptResponse(r records, id core.RequestID, body string, proof core.ReceiptProof, now uint64, notice *responseNotice) (core.FinalResponse, *core.OriginatorHint, error) {
	existing, err := (responseRows{r}).FindByRequest(id)
	if err != nil {
		return core.FinalResponse{}, nil, err
	}
	if existing != nil {
		if err := proof.Verify(id, existing.AttemptID, existing.Route); err != nil {
			return core.FinalResponse{}, nil, err
		}
		if now >= existing.ResponseExpiresAtMs {
			return core.FinalResponse{}, nil, responseExpired()
		}
		if body != existing.Body {
			// Receipt and expiry are checked first. Only a confirmed Codex
			// hook final can turn a different late explicit reply into a no-op.
			var captured bool
			if err := r.one(`SELECT EXISTS(SELECT 1 FROM request_passthrough
				WHERE request_id=? AND state='answered' AND records_reply=1
				AND answer_provider='codex' AND reply_refusal IS NULL
				AND answer_ended_ms=?)`, id, existing.SubmittedAtMs).Scan(&captured); err != nil {
				return core.FinalResponse{}, nil, err
			}
			if captured {
				return *existing, nil, nil
			}
			return core.FinalResponse{}, nil, requestFailure("RESPONSE_CONFLICT", "Request already has a different final response.", 5)
		}
		return *existing, nil, nil
	}
	attempt, err := (requestRows{r}).FindByID(id)
	if err != nil {
		return core.FinalResponse{}, nil, err
	}
	if attempt == nil {
		return core.FinalResponse{}, nil, requestFailure("RESPONSE_REQUEST_NOT_FOUND", "Request was not found.", 3)
	}
	if err := proof.Verify(id, attempt.AttemptID, attempt.Route); err != nil {
		return core.FinalResponse{}, nil, err
	}
	refusal, err := answerRefusal(r, *attempt, now)
	if err != nil {
		return core.FinalResponse{}, nil, err
	}
	if refusal != nil {
		return core.FinalResponse{}, nil, refusal
	}
	if notice != nil {
		if err := releaseGoneWaiter(r, attempt, notice.gone, now); err != nil {
			return core.FinalResponse{}, nil, err
		}
	}
	final, err := storeFinal(r, *attempt, body, now)
	if err != nil || notice == nil {
		return final, nil, err
	}
	if notice.quiet {
		if _, err := r.exec("INSERT INTO quiet_responses(request_id) VALUES (?) ON CONFLICT DO NOTHING", id); err != nil {
			return core.FinalResponse{}, nil, err
		}
	}
	hint, err := claimOriginatorHint(r, *attempt, core.HintReply, notice.calendar, now)
	return final, hint, err
}

func responseExpired() *core.RequestFailure {
	return requestFailure("RESPONSE_EXPIRED", "Final response can no longer be accepted or is no longer retained.", 1)
}

// answerRefusal distinguishes policy refusals from repository failures.
func answerRefusal(r records, attempt core.RequestAttempt, now uint64) (refusal, err error) {
	policy, err := deliveryPolicy(r, attempt.RequestID)
	if err != nil {
		return nil, err
	}
	if policy.mode == "passthrough" {
		return firstFinalRefusal(attempt, policy.mode, now), nil
	}
	var terminalSend bool
	if err := r.one("SELECT EXISTS(SELECT 1 FROM terminal_sends WHERE request_id=?)", attempt.RequestID).
		Scan(&terminalSend); err != nil {
		return nil, err
	}
	if terminalSend {
		return requestFailure("TERMINAL_SEND_ANSWER_REQUIRED", "This request asks to type a line into a terminal; answer it with Allow or Deny on the board or in Pages Chat.", 1), nil
	}
	return firstFinalRefusal(attempt, policy.mode, now), nil
}

func firstFinalRefusal(attempt core.RequestAttempt, mode string, now uint64) error {
	if mode == "passthrough" {
		return requestFailure("RESPONSE_NOT_REQUIRED", "Announcements and typed passthrough messages do not accept replies.", 1)
	}
	switch {
	case attempt.Withdrawal != nil:
		return requestFailure("REQUEST_WITHDRAWN", "Request was withdrawn by its originator.", 5)
	case attempt.Kind == core.RequestKindAnnouncement:
		return requestFailure("RESPONSE_NOT_REQUIRED", "Announcements and typed passthrough messages do not accept replies.", 1)
	case attempt.ResponseSubmittedAtMs != nil || core.ResponseDeadlinePassed(now, attempt.PreparedAtMs, attempt.ExpiresAtMs):
		return responseExpired()
	}
	switch attempt.Status {
	case core.AttemptSending, core.AttemptSent, core.AttemptQueued, core.AttemptUncertain:
		return nil
	default:
		return requestFailure("RESPONSE_STATE_INVALID", "Final response cannot be accepted in the current request state.", 1)
	}
}

func storeFinal(r records, attempt core.RequestAttempt, body string, now uint64) (core.FinalResponse, error) {
	expires, ok := core.RetentionDeadline(now, attempt.RetentionDays)
	if !ok {
		return core.FinalResponse{}, core.ErrAttemptDeadline
	}
	final := core.FinalResponse{
		RequestID: attempt.RequestID, AttemptID: attempt.AttemptID, Route: attempt.Route,
		Body: body, BodyBytes: uint64(len(body)), SubmittedAtMs: now, ResponseExpiresAtMs: expires,
	}
	if err := (responseRows{r}).Insert(final); err != nil {
		return core.FinalResponse{}, err
	}
	result, err := r.exec(`UPDATE request_attempts SET response_submitted_at_ms = ?,
		retention_expires_at_ms = MAX(retention_expires_at_ms, ?)
		WHERE attempt_id = ? AND request_id = ? AND response_submitted_at_ms IS NULL AND withdrawn_at_ms IS NULL`,
		now, expires, attempt.AttemptID, attempt.RequestID)
	if err != nil {
		return core.FinalResponse{}, err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		if err != nil {
			return core.FinalResponse{}, err
		}
		return core.FinalResponse{}, requestState()
	}
	if attempt.Recipient != nil {
		if err := recordCaptureReply(r, *attempt.Recipient, attempt.RequestID, now); err != nil {
			return core.FinalResponse{}, err
		}
	}
	if err := recordExchangeFlow(r, attempt.Recipient, attempt.Originator.IdentityID, core.ExchangeFlowReply, final.BodyBytes, now); err != nil {
		return core.FinalResponse{}, err
	}
	if attempt.Originator.IdentityID != nil {
		if err := raiseAttention(r, attempt.RequestID, *attempt.Originator.IdentityID, false); err != nil {
			return core.FinalResponse{}, err
		}
		if err := freezeReplyAcknowledgement(r, attempt.RequestID); err != nil {
			return core.FinalResponse{}, err
		}
	}
	return final, nil
}

// freezeReplyAcknowledgement keeps the originator's revision with the reply it
// was raised for, so that a reader of the timeline can acknowledge that body.
func freezeReplyAcknowledgement(r records, request core.RequestID) error {
	_, err := r.exec(`INSERT INTO capture_acknowledgements(entry_sequence,request_id,identity_id,revision)
		SELECT e.sequence,a.request_id,a.originator_identity_id,a.attention_revision
		FROM request_attempts a JOIN capture_entries e ON e.kind='reply' AND e.request_id=a.request_id
		WHERE a.request_id=? ON CONFLICT DO NOTHING`, request)
	return err
}

// A reply joins the recipient's captured incoming request, when one exists.
func recordCaptureReply(r records, id core.IdentityID, request core.RequestID, now uint64) error {
	// Who answers a message has it, also when no turn was seen to take it.
	if _, err := r.exec(`UPDATE capture_entries SET delivery='delivered',
			created_ms=CASE delivery WHEN 'pending' THEN ?3 ELSE created_ms END
		WHERE identity_id=?1 AND request_id=?2
		AND kind='input' AND source='incoming' AND delivery<>'delivered'`, id, request, now); err != nil {
		return err
	}
	if _, err := r.exec(`INSERT INTO capture_entries(identity_id,batch_id,kind,request_id,created_ms)
		VALUES(?1,(SELECT batch_id FROM capture_entries
			WHERE identity_id=?1 AND kind='input' AND request_id=?2 AND source='incoming'),
			'reply',?2,?3) ON CONFLICT DO NOTHING`, id, request, now); err != nil {
		return err
	}
	return pruneCaptureTimeline(r, id, now)
}

func (s *RequestService) Result(ctx context.Context, id core.RequestID) (core.ResponseLookup, error) {
	_, result, err := s.selectResult(ctx, id, false)
	return result, err
}

func (s *RequestService) ResultByPrefix(ctx context.Context, input string) (core.RequestID, core.ResponseLookup, error) {
	id, result, err := s.selectResult(ctx, core.RequestID(input), true)
	if !IsBusy(err) {
		return id, result, err
	}
	// Another process writes. The answer needs no write: another look cleans up,
	// and only the statistics miss this one.
	err = s.transact(ctx, true, func(r records, now uint64) (err error) {
		if id, err = selectResultID(r, core.RequestID(input), now); err == nil {
			result, err = lookupResponse(r, id, now)
		}
		return err
	})
	return id, result, err
}

func (s *RequestService) selectResult(ctx context.Context, id core.RequestID, explicit bool) (core.RequestID, core.ResponseLookup, error) {
	if id == "" {
		return "", core.ResponseLookup{}, requestFailure("RESPONSE_INPUT_INVALID", "Response input is invalid.", 1)
	}
	var result core.ResponseLookup
	err := s.transact(ctx, !explicit, func(r records, now uint64) error {
		if explicit {
			if err := pruneRequests(r, now); err != nil {
				return err
			}
			selected, err := selectResultID(r, id, now)
			if err != nil {
				return err
			}
			id = selected
		}
		var err error
		result, err = lookupResponse(r, id, now)
		if err != nil || !explicit || result.Status != core.ResponseAvailable {
			return err
		}
		attempt, err := r.Requests().FindByID(id)
		if err != nil {
			return err
		}
		if attempt == nil {
			return recordExchangeFlow(r, nil, nil, core.ExchangeFlowResult, 0, now)
		}
		return recordExchangeFlow(r, attempt.Recipient, attempt.Originator.IdentityID, core.ExchangeFlowResult, 0, now)
	})
	if err != nil {
		return "", core.ResponseLookup{}, err
	}
	return id, result, nil
}

func lookupResponse(r records, id core.RequestID, now uint64) (core.ResponseLookup, error) {
	response, err := (responseRows{r}).FindByRequest(id)
	if err != nil {
		return core.ResponseLookup{}, err
	}
	if response != nil && now < response.ResponseExpiresAtMs {
		return core.ResponseLookup{Status: core.ResponseAvailable, Final: response}, nil
	}
	attempt, err := (requestRows{r}).FindByID(id)
	if err != nil {
		return core.ResponseLookup{}, err
	}
	if attempt != nil && now < attempt.RetentionExpiresAtMs {
		if attempt.Withdrawal != nil {
			return core.ResponseLookup{Status: core.ResponseWithdrawn, Withdrawal: attempt.Withdrawal}, nil
		}
		policy, err := deliveryPolicy(r, id)
		if err != nil {
			return core.ResponseLookup{}, err
		}
		if attempt.Kind == core.RequestKindAnnouncement || policy.mode == "passthrough" {
			return core.ResponseLookup{Status: core.ResponseNotRequired}, nil
		}
	}
	return core.ResponseLookup{Status: core.ResponseUnavailable}, nil
}

func selectResultID(r records, input core.RequestID, now uint64) (core.RequestID, error) {
	var exact bool
	if err := r.one(`SELECT EXISTS(SELECT 1 FROM request_attempts WHERE request_id = ?1
		UNION ALL SELECT 1`+exactResponse+")", input).Scan(&exact); err != nil {
		return "", err
	}
	if exact {
		return input, nil
	}
	lower, upper, err := resultPrefixRange(string(input))
	if err != nil || lower == "" {
		return input, err
	}
	const matches = `SELECT request_id FROM request_attempts WHERE request_id >= ?1 AND request_id < ?2 AND retention_expires_at_ms > ?3`
	rows, err := r.query("SELECT request_id FROM ("+matches+") ORDER BY request_id LIMIT 6", lower, upper, now)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var sample []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", err
		}
		sample = append(sample, id)
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	switch len(sample) {
	case 0:
		return input, nil
	case 1:
		return core.RequestID(sample[0]), nil
	}
	message := "Request-ID prefix is ambiguous: "
	if len(sample) > 5 {
		var count uint64
		if err := r.one("SELECT COUNT(*) FROM ("+matches+")", lower, upper, now).Scan(&count); err != nil {
			return "", err
		}
		message += strings.Join(sample[:5], ", ") + fmt.Sprintf("; …and %d more", count-5)
	} else {
		message += strings.Join(sample, ", ")
	}
	return "", requestFailure("USAGE_ERROR", message, 1)
}

func resultPrefixRange(input string) (string, string, error) {
	prefix, prefixed := strings.CutPrefix(input, "req_")
	if len(prefix) > 36 || (prefixed && len(prefix) == 36) {
		return "", "", nil
	}
	hex := 0
	for index, b := range []byte(prefix) {
		switch index {
		case 8, 13, 18, 23:
			if b != '-' {
				return "", "", nil
			}
		default:
			if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F') {
				return "", "", nil
			}
			hex++
		}
	}
	if hex < 8 {
		return "", "", requestFailure("USAGE_ERROR", "Request-ID prefixes require at least 8 hex characters.", 1)
	}
	lower := "req_" + strings.ToLower(prefix)
	upper := []byte(lower)
	upper[len(upper)-1]++
	return lower, string(upper), nil
}

type storedPolicy struct {
	remoteDevice string
	urgent       bool
	automatic    bool
	kind         string
	mode         string
}

func (p storedPolicy) ordinary() bool {
	return p.automatic && p.mode == string(core.RequestDeliveryRequest)
}

func deliveryPolicy(r records, id core.RequestID) (storedPolicy, error) {
	var p storedPolicy
	err := r.one("SELECT urgent, automatic, kind, mode, COALESCE(remote_device,'') FROM request_delivery_policies WHERE request_id = ?", id).
		Scan(&p.urgent, &p.automatic, &p.kind, &p.mode, &p.remoteDevice)
	if isNoRows(err) {
		return storedPolicy{automatic: true, kind: "fyi", mode: "request"}, nil
	}
	return p, err
}
