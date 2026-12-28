package storage

import (
	"context"
	"crypto/rand"
	"strconv"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type requestWake struct {
	state    core.WakeState
	deadline *uint64
}

func readRequestWake(r records, id core.RequestID) (requestWake, error) {
	var w requestWake
	err := r.one("SELECT wake_state,receipt_deadline_ms FROM request_attempts WHERE request_id=?", id).Scan(&w.state, &w.deadline)
	if err == nil && !w.state.Valid() {
		return w, requestState()
	}
	return w, err
}

func (w requestWake) observed(now uint64) core.WakeState {
	if w.state == core.WakeUncertain && w.deadline != nil && now < *w.deadline {
		return core.WakeClaimed
	}
	return w.state
}

func (w requestWake) ownsDeadline(expected *uint64) bool {
	if expected == nil {
		return w.state == core.WakeClaimed && w.deadline == nil
	}
	return w.state == core.WakeUncertain && w.deadline != nil && *w.deadline == *expected
}

func liveWakeRequest(a core.RequestAttempt, now uint64) bool {
	return a.ResponseSubmittedAtMs == nil && a.Withdrawal == nil && now < a.ExpiresAtMs && now < a.RetentionExpiresAtMs
}

type releasedWakeIntent struct {
	core.ReleasedWakeQuery
	mode core.RequestDeliveryMode
}

func (s *RequestService) ClaimReleasedWake(ctx context.Context, q core.ReleasedWakeQuery) (core.ReleasedWakeClaim, error) {
	return s.claimWake(ctx, releasedWakeIntent{ReleasedWakeQuery: q, mode: core.RequestDeliveryRequest})
}

func (s *RequestService) claimWake(ctx context.Context, q releasedWakeIntent) (core.ReleasedWakeClaim, error) {
	if q.RequestID == "" || q.RecipientID == "" {
		return core.ReleasedWakeClaim{}, requestState()
	}
	if q.ReceiptDeadlineMs != nil {
		deadline := *q.ReceiptDeadlineMs
		if !safeTime(deadline) {
			return core.ReleasedWakeClaim{}, requestState()
		}
		q.ReceiptDeadlineMs = &deadline
	}
	var generation core.WakeClaimGeneration
	if _, err := rand.Read(generation[:]); err != nil {
		return core.ReleasedWakeClaim{}, err
	}
	cal, err := s.store.loadDigestCalendar(ctx)
	if err != nil {
		return core.ReleasedWakeClaim{}, err
	}
	var claim core.ReleasedWakeClaim
	err = s.transact(ctx, false, func(r records, now uint64) error {
		var err error
		claim, err = claimReleasedWake(r, q, cal, now)
		return err
	})
	if err != nil {
		return core.ReleasedWakeClaim{}, err
	}
	if claim.Claimed {
		s.wakeLock.Lock()
		if s.wakes == nil {
			s.wakes = make(map[core.WakeClaimGeneration]releasedWakeIntent)
		}
		s.wakes[generation] = q
		s.wakeLock.Unlock()
		claim.Generation = &generation
	}
	return claim, nil
}

func claimReleasedWake(r records, q releasedWakeIntent, cal digestCalendar, now uint64) (core.ReleasedWakeClaim, error) {
	var claim core.ReleasedWakeClaim
	attempt, err := (requestRows{r}).FindByID(q.RequestID)
	if err != nil {
		return claim, err
	}
	if attempt == nil {
		return claim, sendNowNotFound()
	}
	if attempt.Route.Kind != core.RequestRouteInbox || !matchesIdentity(attempt.Route.Recipient, q.RecipientID) {
		return claim, requestState()
	}
	wake, err := readRequestWake(r, q.RequestID)
	if err != nil {
		return claim, err
	}
	claim.State = wake.observed(now)
	if claim.State != core.WakeNotAttempted || attempt.Status != core.AttemptQueued {
		return claim, nil
	}
	policy, err := deliveryPolicy(r, q.RequestID)
	if err != nil || attempt.Kind != q.Kind() || !policy.automatic || policy.mode != string(q.mode) {
		return claim, err
	}
	if q.ReceiptDeadlineMs != nil && now >= *q.ReceiptDeadlineMs {
		return claim, requestState()
	}
	if q.mode != core.RequestDeliveryPassthrough {
		d, err := digestRecipientEvidence(r, q.RecipientID)
		if err != nil {
			return claim, err
		}
		if d.memberQuestion() {
			claim.MemberQuestion, err = holdDueItem(r, q.RecipientID, q.RequestID, core.DigestKind(policy.kind), core.DigestSourceIncoming, policy.urgent, cal, now)
			if err == nil && !claim.MemberQuestion {
				err = requestState()
			}
			return claim, err
		}
	}
	claim.DigestUntilMs, err = holdReleasedWake(r, *attempt, policy, cal, now)
	if err != nil || claim.DigestUntilMs != nil {
		return claim, err
	}
	if err := claimWakeState(r, q.ReleasedWakeQuery); err != nil {
		return claim, err
	}
	eligible, err := activeWakeRecipient(r, q.RequestID, q.RecipientID)
	if err != nil {
		return claim, err
	}
	if attempt.ResponseSubmittedAtMs != nil || !eligible {
		claim.State = core.WakeUnavailable
		return claim, settleReleasedWakeRows(r, q, core.WakeUnavailable, now)
	}
	if err := recordWakeCapture(r, *attempt, "pending", now); err != nil {
		return claim, err
	}
	if q.mode == core.RequestDeliveryPassthrough {
		if err := startPassthroughCapture(r, attempt.RequestID, now); err != nil {
			return claim, err
		}
	}
	claim.State, claim.Claimed = core.WakeClaimed, true
	return claim, nil
}

func claimWakeState(r records, q core.ReleasedWakeQuery) error {
	ok, err := affectedOne(r.exec(`UPDATE request_attempts SET receipt_deadline_ms=?2,
		wake_state=CASE WHEN ?2 IS NULL THEN 'claimed' ELSE 'uncertain' END
		WHERE request_id=?1 AND status='queued' AND route_kind='inbox' AND request_kind=?4
		  AND recipient_identity_id=?3 AND wake_state='not_attempted'`, q.RequestID, q.ReceiptDeadlineMs, q.RecipientID, q.Kind()))
	if err != nil || !ok {
		return requiredMutation(ok, err, "wake changed during claim")
	}
	return nil
}

func holdReleasedWake(r records, a core.RequestAttempt, p storedPolicy, cal digestCalendar, now uint64) (*uint64, error) {
	var exists bool
	err := r.one(`SELECT EXISTS(SELECT 1 FROM focus_items WHERE identity_id=? AND request_id=? AND source='incoming')`,
		*a.Route.Recipient, a.RequestID).Scan(&exists)
	if err != nil {
		return nil, err
	}
	// Send-now elevates the stored policy explicitly. A normal release
	// (including approval after preparation) keeps the original deadline.
	var deadline *uint64
	if !p.urgent && p.mode == string(core.RequestDeliveryRequest) {
		present, err := digestTables(r, false)
		if err != nil {
			return nil, err
		}
		if present {
			if err := r.one("SELECT (SELECT eligible_ms FROM digest_priorities WHERE request_id=? AND effective='low')", a.RequestID).Scan(&deadline); err != nil {
				return nil, err
			}
		}
	}
	if exists && deadline != nil {
		return holdLowWake(r, a, cal, *deadline, now)
	}
	if exists {
		policy, err := digestPolicy(r, *a.Route.Recipient)
		if err != nil {
			return nil, err
		}
		var until uint64
		if policy != nil {
			until = policy.UntilMs
		}
		return &until, nil
	}
	input := core.PrepareRequest{
		RequestID: a.RequestID, Originator: a.Originator, Route: a.Route, Recipient: a.Recipient,
		DeliveryPolicy: &core.RequestDeliveryPolicy{Urgent: p.urgent, Kind: core.DigestKind(p.kind),
			Automatic: p.automatic, Mode: core.RequestDeliveryMode(p.mode)},
	}
	if deadline != nil {
		input.DeliveryPolicy.Priority = "low"
		input.DeliveryPolicy.LowMaxWaitMs = subtractUsageMs(*deadline, now)
	}
	hold, err := incomingDigestHold(r, input, cal, now)
	if err != nil || hold == nil {
		return nil, err
	}
	if err := recordIncomingDigestHold(r, input, *hold, now); err != nil {
		return nil, err
	}
	if deadline != nil && now >= *deadline {
		return holdLowWake(r, a, cal, *deadline, now)
	}
	return &hold.until, nil
}

// The direct wake and Digest checklist compete in the same writer. A direct
// wake may take only its own due, unsealed item under the idle receiving gates.
func holdLowWake(r records, a core.RequestAttempt, cal digestCalendar, deadline, now uint64) (*uint64, error) {
	id := *a.Route.Recipient
	identity, err := r.Identities().FindByID(id)
	if err != nil || identity == nil {
		return &deadline, err
	}
	policy, err := digestPolicy(r, id)
	if err != nil {
		return nil, err
	}
	e, err := digestEligibilityFor(r, identity, policy, cal, core.DigestOpportunityIdle, now)
	if err != nil {
		return nil, err
	}
	taken, err := affectedOne(r.exec("DELETE FROM focus_items WHERE sequence IN (SELECT i.sequence"+e.selectedFrom()+
		" AND i.request_id=?4 AND "+digestIncoming+" AND "+e.opener()+")", id, e.through, now, a.RequestID))
	if err != nil || !taken {
		return &deadline, err
	}
	return nil, nil
}

func activeWakeRecipient(r records, request core.RequestID, recipient core.IdentityID) (bool, error) {
	var eligible bool
	err := r.one(`SELECT EXISTS(
		SELECT 1 FROM request_attempts a JOIN identities i ON i.id=a.recipient_identity_id
		WHERE a.request_id=?1 AND i.id=?2 AND i.retired_at_ms IS NULL
		AND (a.room_id IS NULL OR EXISTS(SELECT 1 FROM office_meeting_members m
			JOIN office_meeting_rooms z ON z.room_id=m.room_id
			WHERE z.room_id=a.room_id AND z.retired=0 AND m.identity_id=i.id)))`,
		request, recipient).Scan(&eligible)
	return eligible, err
}

func (s *RequestService) readWakeProof(proof core.ReleasedWakeProof) (releasedWakeIntent, error) {
	query, ok := s.wakes[proof.Generation]
	if !ok || query.RequestID != proof.RequestID || query.RecipientID != proof.RecipientID {
		return releasedWakeIntent{}, requestState()
	}
	return query, nil
}

func (s *RequestService) ReadClaimedWake(ctx context.Context, proof core.ReleasedWakeProof) (*core.ReleasedWakePayload, error) {
	s.wakeLock.Lock()
	defer s.wakeLock.Unlock()
	q, err := s.readWakeProof(proof)
	if err != nil {
		return nil, err
	}
	var payload *core.ReleasedWakePayload
	err = s.transact(ctx, true, func(r records, now uint64) error {
		var err error
		payload, err = readClaimedWakePayload(r, q, now)
		return err
	})
	if err != nil {
		return nil, err
	}
	return payload, nil
}

func readClaimedWakePayload(r records, q releasedWakeIntent, now uint64) (*core.ReleasedWakePayload, error) {
	attempt, err := (requestRows{r}).FindByID(q.RequestID)
	if err != nil || attempt == nil {
		return nil, err
	}
	live := liveWakeRequest
	if q.SendNow {
		live = sendNowLive
	}
	if attempt.Kind != q.Kind() || attempt.Status != core.AttemptQueued ||
		attempt.Route.Kind != core.RequestRouteInbox || !matchesIdentity(attempt.Route.Recipient, q.RecipientID) ||
		!live(*attempt, now) {
		return nil, nil
	}
	wake, err := readRequestWake(r, q.RequestID)
	if err != nil {
		return nil, err
	}
	if !wake.ownsDeadline(q.ReceiptDeadlineMs) {
		return nil, requestState()
	}
	if wake.observed(now) != core.WakeClaimed {
		return nil, nil
	}
	eligible, err := activeWakeRecipient(r, q.RequestID, q.RecipientID)
	if err != nil || !eligible {
		return nil, err
	}
	rawID, prefixed := strings.CutPrefix(string(q.RequestID), "req_")
	if !prefixed || !canonicalBindingID(rawID) {
		return nil, nil
	}
	var prompt *string
	err = r.one(`SELECT message_text FROM request_attempts
		WHERE request_id=? AND message_expires_at_ms>? AND message_bytes IS NOT NULL`, q.RequestID, now).Scan(&prompt)
	if isNoRows(err) || err == nil && prompt == nil {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if q.mode == core.RequestDeliveryPassthrough {
		return &core.ReleasedWakePayload{Attempt: *attempt, Message: *prompt}, nil
	}
	policy, err := deliveryPolicy(r, q.RequestID)
	if err != nil {
		return nil, err
	}
	sender := "unknown"
	if attempt.Originator.IdentityID != nil {
		identity, err := (identityRows{r}).FindByID(*attempt.Originator.IdentityID)
		if err != nil {
			return nil, err
		}
		if identity != nil {
			sender = requestSenderPreview(string(identity.Name))
		}
	} else if attempt.Origin == core.RequestOriginAutomation {
		sender, err = automationSenderLabel(r, q.RequestID)
		if err != nil {
			return nil, err
		}
	}
	root, err := readRequestThreadRoot(r, q.RequestID, now)
	if err != nil {
		return nil, err
	}
	return &core.ReleasedWakePayload{Attempt: *attempt, Message: *prompt, RemoteDevice: policy.remoteDevice, SenderName: sender, ThreadRoot: root}, nil
}

// Native orchestration/jobs/read.rs::job_for_request attributes an anonymous
// automation request through the latest canonical dispatch receipt.
func automationSenderLabel(r records, requestID core.RequestID) (string, error) {
	var number uint64
	var title *string
	err := r.one(`SELECT j.number,j.title FROM orchestration_job_runs r
		JOIN orchestration_jobs j ON j.id=r.job_id
		JOIN office_dispatch_operations o ON o.operation_id=r.operation_id
		WHERE EXISTS(SELECT 1 FROM json_each(CASE WHEN json_valid(o.receipt) THEN o.receipt ELSE '{}' END,'$.items')
			WHERE json_extract(value,'$.requestId')=?)
		ORDER BY r.id DESC LIMIT 1`, requestID).Scan(&number, &title)
	switch {
	case isNoRows(err):
		return "cron", nil
	case err != nil:
		return "", err
	case title != nil:
		return requestSenderPreview("cron " + *title), nil
	default:
		return "cron #" + strconv.FormatUint(number, 10), nil
	}
}

// Native previews replace line separators, display controls and bidi markers
// with spaces, and count Unicode scalars rather than bytes.
func requestSenderPreview(name string) string {
	name = strings.ReplaceAll(name, "\r\n", "\n")
	var label strings.Builder
	var count int
	for _, r := range name {
		if count == 160 {
			break
		}
		if unicode.IsControl(r) || r == '\u061c' || r == '\u200e' || r == '\u200f' ||
			r >= '\u2028' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069' {
			r = ' '
		}
		label.WriteRune(r)
		count++
	}
	return label.String()
}

func (s *RequestService) SettleReleasedWake(ctx context.Context, in core.ReleasedWakeSettlement) error {
	held := in.Outcome == core.WakeQuestion
	if held {
		in.Outcome = core.WakeUnavailable
	}
	if !in.Outcome.IsSettlement() {
		return requestState()
	}
	s.wakeLock.Lock()
	defer s.wakeLock.Unlock()
	q, err := s.readWakeProof(in.Proof)
	if err != nil {
		return err
	}
	// A lost settlement never grants a new send, even when the SQLite
	// outcome is unknown. Only a committed unavailable state can reopen.
	delete(s.wakes, in.Proof.Generation)
	return s.transact(ctx, false, func(r records, now uint64) error {
		if err := settleReleasedWakeRows(r, q, in.Outcome, now); err != nil {
			return err
		}
		if held && q.mode == core.RequestDeliveryRequest {
			policy, err := deliveryPolicy(r, q.RequestID)
			if err != nil {
				return err
			}
			return queueQuestion(r, q.RecipientID, q.RequestID, core.DigestKind(policy.kind), core.DigestSourceIncoming, now)
		}
		return nil
	})
}

func settleReleasedWakeRows(r records, q releasedWakeIntent, outcome core.WakeState, now uint64) error {
	if err := settleWakeState(r, q.RequestID, q.RecipientID, q.ReceiptDeadlineMs, outcome, now); err != nil {
		return err
	}
	if err := settleWakeCapture(r, q.RequestID, outcome, now); err != nil {
		return err
	}
	if q.mode == core.RequestDeliveryPassthrough {
		return settlePassthroughCapture(r, q, outcome, now)
	}
	if outcome == core.WakeUnavailable {
		// Only proved-unsent wake settlement returns this invocation's
		// reserved cadence. Clearing the bit prevents a later double refund.
		var cadenceOwner *core.IdentityID
		err := r.one(`UPDATE request_attempts SET cadence_reserved = 0
			WHERE request_id = ? AND cadence_reserved = 1 RETURNING identity_id`, q.RequestID).Scan(&cadenceOwner)
		if err != nil && !isNoRows(err) {
			return err
		}
		return (requestRows{r}).refundPreamble(cadenceOwner, now)
	}
	if outcome != core.WakeSent {
		return nil
	}
	attention, err := getAttention(r, incomingAttention, q.RecipientID, q.RequestID, now)
	if err != nil || attention.acknowledged {
		return err
	}
	_, err = r.exec(`UPDATE request_attempts SET recipient_attention_acknowledged_revision=?
		WHERE request_id=? AND recipient_identity_id=? AND recipient_attention_revision=?`,
		attention.revision, q.RequestID, q.RecipientID, attention.revision)
	return err
}

func settleWakeState(r records, request core.RequestID, recipient core.IdentityID, deadline *uint64, outcome core.WakeState, now uint64) error {
	wake, err := readRequestWake(r, request)
	if err != nil {
		return err
	}
	if !wake.ownsDeadline(deadline) || outcome != core.WakeUncertain && wake.observed(now) != core.WakeClaimed {
		return requestState()
	}
	ok, err := affectedOne(r.exec(`UPDATE request_attempts SET wake_state=?,receipt_deadline_ms=NULL
		WHERE request_id=? AND recipient_identity_id=? AND route_kind='inbox'`, outcome, request, recipient))
	if err != nil || !ok {
		return requiredMutation(ok, err, "wake changed during settlement")
	}
	return nil
}

func settleWakeCapture(r records, request core.RequestID, outcome core.WakeState, now uint64) error {
	if outcome == core.WakeUnavailable {
		// The message keeps its place; only its link to a turn goes.
		_, err := r.exec(`UPDATE capture_entries SET batch_id=NULL WHERE request_id=? AND kind='input'
			AND source='incoming' AND checklist_id IS NULL AND delivery='pending'`, request)
		return err
	}
	attempt, err := (requestRows{r}).FindByID(request)
	if err != nil {
		return err
	}
	if attempt == nil {
		return requestState()
	}
	captureState := "delivered"
	if outcome == core.WakeUncertain {
		captureState = "uncertain"
	}
	return recordWakeCapture(r, *attempt, captureState, now)
}

func recordWakeCapture(r records, attempt core.RequestAttempt, delivery string, now uint64) error {
	if delivery != "pending" {
		var batch *string
		err := r.one(`UPDATE capture_entries SET delivery=?2,created_ms=?3 WHERE request_id=?1 AND kind='input'
			AND source='incoming' AND checklist_id IS NULL AND delivery='pending' RETURNING batch_id`,
			attempt.RequestID, delivery, now).Scan(&batch)
		if err != nil && !isNoRows(err) || batch != nil {
			return err
		}
	}
	recipient, err := digestRecipientEvidence(r, *attempt.Route.Recipient)
	if err != nil {
		return err
	}
	activity := wakeActivity(recipient)
	if activity == nil || core.DigestPhase(activity.State) != core.DigestPhaseWorking ||
		recipient.binding.Session.RuntimeState != "running" {
		return nil
	}
	binding := recipient.binding
	var batch string
	err = r.one(`SELECT id FROM capture_batches WHERE identity_id=? AND binding_id=? AND driver=?
		AND session_id=? AND runtime_pid=? AND runtime_start=? AND closed_ms IS NULL`, binding.IdentityID, binding.ID,
		*recipient.driver, activity.Session, activity.PID, activity.Start).Scan(&batch)
	if isNoRows(err) {
		batch, err = beginPromptBatch(r, promptBoundary{
			binding: *binding, driver: *recipient.driver,
			runtime: core.ProcessIncarnation{PID: activity.PID, StartIdentity: activity.Start},
			session: activity.Session, turn: activity.Turn, now: now,
		})
		if err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	_, err = r.exec(`INSERT INTO capture_entries(identity_id,batch_id,kind,request_id,source,delivery,created_ms)
		VALUES (?,?,'input',?,'incoming',?,?) ON CONFLICT(identity_id,request_id,source) WHERE kind='input'
		DO UPDATE SET batch_id=excluded.batch_id WHERE batch_id IS NULL`, binding.IdentityID, batch, attempt.RequestID, delivery, now)
	return err
}
