package storage

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.PassthroughWaker = (*RequestService)(nil)

func isPassthroughInput(in core.PrepareRequest) bool {
	return in.DeliveryPolicy != nil && in.DeliveryPolicy.Mode == core.RequestDeliveryPassthrough
}

func admitPassthroughInput(r records, in core.PrepareRequest) error {
	invalid := func() error {
		return requestFailure("REQUEST_INPUT_INVALID", "Passthrough is a person's own message to an identified agent.", 1)
	}
	if in.Kind != core.RequestKindRequest || in.Route.Kind != core.RequestRouteInbox || in.Originator.IdentityID == nil {
		return invalid()
	}
	person, err := digestIsUser(r, *in.Originator.IdentityID)
	if err != nil {
		return err
	}
	if !person {
		return invalid()
	}
	return nil
}

func (s *RequestService) ClaimPassthroughWake(ctx context.Context, requestID core.RequestID, recipientID core.IdentityID) (core.ReleasedWakeClaim, error) {
	return s.claimWake(ctx, releasedWakeIntent{
		ReleasedWakeQuery: core.ReleasedWakeQuery{RequestID: requestID, RecipientID: recipientID},
		mode:              core.RequestDeliveryPassthrough,
	})
}

// ReplyCapturingDriver selects a verified recipient before rendering its prompt.
// A managed Codex start can prove the first turn before activity exists.
func (s *RequestService) ReplyCapturingDriver(ctx context.Context, id core.IdentityID) (core.DriverName, error) {
	var driver core.DriverName
	err := s.store.transact(ctx, true, func(r records) error {
		recipient, err := digestRecipientEvidence(r, id)
		if isNoRows(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if recipient.rememberedDriver != nil && *recipient.rememberedDriver == core.DriverCodex {
			verified, err := managedCodexReplyTarget(r, recipient)
			if verified {
				driver = core.DriverCodex
			}
			return err
		}
		if recipient.activity() != nil && recipient.rememberedDriver != nil {
			if name := core.DriverName(*recipient.rememberedDriver); name.CapturesReplies() {
				driver = name
			}
		}
		return nil
	})
	return driver, err
}

// ManagedCodexReplySession is optional, read-only evidence for refusal guidance.
// The session selects a candidate. The caller still has to prove its ancestry.
func ManagedCodexReplySession(ctx context.Context, root home.Root, session string) (*core.ResumeSnapshot, error) {
	var verified *core.ResumeSnapshot
	err := withCallerSessionRead(ctx, root, "Codex reply guidance", func(r records) error {
		snapshot, err := r.Bindings().ReadBoundResumeBySession(core.DriverCodex, session)
		if err != nil || snapshot == nil || snapshot.PriorBinding == nil {
			return err
		}
		recipient, err := digestRecipientEvidence(r, snapshot.Identity.ID)
		if err != nil {
			return err
		}
		ok, err := managedCodexReplyTarget(r, recipient)
		if ok && err == nil {
			verified = snapshot
		}
		return err
	})
	return verified, err
}

func managedCodexReplyTarget(r records, d digestRecipient) (bool, error) {
	if d.binding == nil || !d.currentUsage {
		return false, nil
	}
	b := d.binding
	s := b.Session
	if s.LaunchOwner == nil || s.Runtime == nil || s.RuntimeState != "running" || s.PlainProgram != nil || s.ProviderSessionID == nil {
		return false, nil
	}
	launch, err := (bindingRows{r}).findLaunchIntent(ports.LaunchIntent{Expected: *b, Owner: *s.LaunchOwner})
	if err != nil || launch == nil || launch.status != "admitted" || launch.driver != core.DriverCodex {
		return false, err
	}
	if d.activity() != nil {
		return codexPromptSelectionMatches(r, b.ID, *s.Runtime, *s.ProviderSessionID, nil)
	}
	// The startup marker comes from the verified SessionStart callback. A
	// lease, resumed thread ID or preferred driver alone is insufficient.
	start := d.state.NoStartupIdle
	if start == nil || !d.matchesSession(start.Session, start.PID, start.Start) {
		return false, nil
	}
	fingerprint, err := launchPreferencesFingerprint(r, b.ID)
	return err == nil && launch.digest == fingerprint, err
}

// StartReplyCapture records the exact text before a claimed wake types it.
func (s *RequestService) StartReplyCapture(ctx context.Context, id core.RequestID, prompt string) (bool, error) {
	return s.startCaptureFor(ctx, id, prompt, true)
}

// StartChecklistReplyCapture is the same capture after a checklist, rather
// than the individual wake, was claimed.
func (s *RequestService) StartChecklistReplyCapture(ctx context.Context, id core.RequestID, prompt string) (bool, error) {
	return s.startCaptureFor(ctx, id, prompt, false)
}

func (s *RequestService) startCaptureFor(ctx context.Context, id core.RequestID, prompt string, wakeClaimed bool) (bool, error) {
	if id == "" || prompt == "" {
		return false, requestState()
	}
	var started bool
	err := s.transact(ctx, false, func(r records, now uint64) error {
		var err error
		started, err = startCaptureFor(r, id, prompt, now, wakeClaimed)
		return err
	})
	return started && err == nil, err
}

// StartDigestReplyCapture binds an idle checklist's exact paste to its one replyable request.
func (s *Storage) StartDigestReplyCapture(ctx context.Context, id core.RequestID, prompt string, now uint64) (bool, error) {
	if id == "" || prompt == "" || !safeTime(now) {
		return false, requestState()
	}
	var started bool
	err := s.transact(ctx, false, func(r records) error {
		var err error
		started, err = startCaptureFor(r, id, prompt, now, false)
		return err
	})
	return started && err == nil, err
}

func startCaptureFor(r records, id core.RequestID, prompt string, now uint64, wakeClaimed bool) (bool, error) {
	attempt, err := r.Requests().FindByID(id)
	if err != nil || attempt == nil || attempt.Kind != core.RequestKindRequest || attempt.ResponseSubmittedAtMs != nil {
		return false, err
	}
	if wakeClaimed {
		wake, err := readRequestWake(r, id)
		if err != nil || wake.observed(now) != core.WakeClaimed {
			return false, err
		}
	}
	policy, err := deliveryPolicy(r, id)
	if err != nil || policy.mode != string(core.RequestDeliveryRequest) {
		return false, err
	}
	_, err = r.exec(`INSERT INTO request_passthrough(request_id,delivered_at_ms,state,prompt_text,records_reply)
		VALUES(?,?,'pending',?,1) ON CONFLICT(request_id) DO NOTHING`, id, now, prompt)
	return err == nil, err
}

func startPassthroughCapture(r records, id core.RequestID, now uint64) error {
	// A prompt hook may observe the pasted text before delivery settles.
	_, err := r.exec(`INSERT INTO request_passthrough(request_id,delivered_at_ms,state)
		VALUES(?,?,'pending') ON CONFLICT(request_id) DO NOTHING`, id, now)
	return err
}

func settlePassthroughCapture(r records, q releasedWakeIntent, outcome core.WakeState, now uint64) error {
	switch outcome {
	case core.WakeUnavailable:
		// An exact prompt may already have bound this capture; that evidence
		// survives even when the sender could not confirm the input.
		_, err := r.exec("DELETE FROM request_passthrough WHERE request_id=? AND state='pending'", q.RequestID)
		return err
	case core.WakeUncertain:
		return nil
	}
	attempt, err := r.Requests().FindByID(q.RequestID)
	if err != nil {
		return err
	}
	if attempt == nil || attempt.Originator.IdentityID == nil {
		return requestState()
	}
	if err := foldPassthroughIntoRunningTurn(r, *attempt, q.RecipientID, now); err != nil {
		return err
	}
	// The typed input is already in the pane. Saving it as the answer to
	// the oldest reverse request never claims an advisory hint.
	answers, err := openRequests(r, *attempt.Originator.IdentityID, &q.RecipientID, defaultExchangeLimit, now)
	if err != nil || len(answers) == 0 {
		return err
	}
	reverse, err := r.Requests().FindByID(answers[0].RequestID)
	if err != nil {
		return err
	}
	if reverse == nil {
		return requestState()
	}
	var prompt *string
	err = r.one(`SELECT CASE WHEN message_expires_at_ms>? AND message_bytes IS NOT NULL THEN message_text END
		FROM request_attempts WHERE request_id=?`, now, attempt.RequestID).Scan(&prompt)
	if err != nil || prompt == nil {
		return err
	}
	_, err = storeFinal(r, *reverse, *prompt, now)
	return err
}

func foldPassthroughIntoRunningTurn(r records, attempt core.RequestAttempt, recipient core.IdentityID, now uint64) error {
	evidence, err := digestRecipientEvidence(r, recipient)
	if err != nil || evidence.driver == nil || *evidence.driver != core.DriverClaude {
		return err
	}
	// Native folds_queued_text is true only for Claude. Match the current
	// remembered session and runtime and the turn active before preparation.
	activity := evidence.activity()
	if activity == nil || evidence.binding.Session.RuntimeState != "running" || core.DigestPhase(activity.State) != core.DigestPhaseWorking {
		return nil
	}
	typedAt := attempt.PreparedAtMs
	if attempt.SendingAtMs != nil {
		typedAt = *attempt.SendingAtMs
	}
	if activity.SinceMs > typedAt {
		return nil
	}
	_, err = r.exec(`UPDATE request_passthrough SET state='bound',bound_session=?,bound_turn=?,bound_at_ms=?,folded=1
		WHERE request_id=? AND state='pending'`, activity.Session, activity.Turn, now, attempt.RequestID)
	return err
}
