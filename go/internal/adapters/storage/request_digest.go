package storage

import (
	"encoding/json/v2"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Admission and insertion use the same immediate write transaction. Counting
// grants rather than attempts keeps downgraded sends from extending the window.
func admitPriority(r records, p *core.RequestDeliveryPolicy, sender *core.IdentityID, now uint64) error {
	if _, err := digestTables(r, true); err != nil {
		return err
	}
	p.Urgent = p.Priority == "urgent"
	if !p.Urgent {
		return nil
	}
	var grants int
	err := r.one(`SELECT COUNT(*) FROM (SELECT 1 FROM request_attempts a
 JOIN digest_priorities p ON p.request_id=a.request_id
 WHERE a.originator_identity_id IS ? AND a.prepared_at_ms>? AND p.effective='urgent' LIMIT 3)`, sender, subtractUsageMs(now, 3600000)).Scan(&grants)
	p.Urgent = grants < 3
	return err
}
func effectivePriority(p core.RequestDeliveryPolicy) string {
	if p.Priority == "urgent" && !p.Urgent {
		return "normal"
	}
	return p.Priority
}
func recordPriority(r records, in core.PrepareRequest, now uint64) error {
	p := in.DeliveryPolicy
	if p.Priority == "" {
		return nil
	}
	// Freeze the sender's deadline with the attempt. Other priorities have
	// zero wait. prepareAttempt already checked the full one-hour horizon.
	eligible := now + p.LowMaxWaitMs
	_, err := r.exec("INSERT INTO digest_priorities(request_id,requested,effective,eligible_ms) VALUES(?,?,?,?)", in.RequestID, p.Priority, effectivePriority(*p), eligible)
	return err
}

func insertRequestDeliveryPolicy(r records, id core.RequestID, p core.RequestDeliveryPolicy) error {
	_, err := r.exec(`INSERT INTO request_delivery_policies(request_id,urgent,kind,automatic,mode,remote_device)
		VALUES(?,?,?,?,?,NULLIF(?,''))`, id, p.Urgent, p.Kind, p.Automatic, p.Mode, p.RemoteDevice)
	return err
}

type digestHoldAdmission struct {
	question                         bool
	until                            uint64
	receiving                        core.OrchReceivingMode
	contextTokens, contextObservedAt *uint64
	phase                            *core.DigestPhase
}

func incomingDigestHold(r records, in core.PrepareRequest, cal digestCalendar, now uint64) (*digestHoldAdmission, error) {
	p := in.DeliveryPolicy
	if p == nil || !p.Automatic || in.Route.Kind != core.RequestRouteInbox || in.Recipient == nil {
		return nil, nil
	}
	identity, err := r.Identities().FindByID(*in.Recipient)
	if err != nil || identity == nil {
		return nil, err
	}
	recipient, err := digestRecipientEvidence(r, identity.ID)
	if err != nil {
		return nil, err
	}
	if p.Mode != core.RequestDeliveryPassthrough && recipient.memberQuestion() {
		hold := digestArrival(recipient, now)
		hold.question = true
		hold.until = now
		return &hold, nil
	}
	legacy, err := digestPolicy(r, identity.ID)
	if err != nil || legacy == nil || legacy.UntilMs <= now {
		return nil, err
	}
	person, err := digestIsUser(r, identity.ID)
	if err != nil || person {
		return nil, err
	}
	if in.Originator.IdentityID != nil {
		person, err = digestIsUser(r, *in.Originator.IdentityID)
		if err != nil || person {
			return nil, err
		}
	}
	if !recipient.canReportIdle() {
		return nil, nil
	}
	// The policy's tick owns the deadline. Low uses its own wait even in
	// direct mode or from the owner.
	if p.Priority == "low" && p.Mode == core.RequestDeliveryRequest {
		hold := digestArrival(recipient, now)
		hold.until = now + p.LowMaxWaitMs
		return &hold, nil
	}
	resolved, err := resolveDigestReceiving(r, identity, cal, now)
	if err != nil {
		return nil, err
	}

	fromOwner := in.Originator.IdentityID != nil && *in.Originator.IdentityID == legacy.OwnerID
	switch {
	case resolved.mode == core.OrchReceivingDirect || p.Urgent && resolved.mode != core.OrchReceivingHold:
		return nil, nil
	case fromOwner && (resolved.mode == "" || resolved.source.Kind == core.OrchSourceBase &&
		(resolved.mode == core.OrchReceivingAuto || resolved.mode == core.OrchReceivingBatch)):
		return nil, nil
	}
	until := legacy.UntilMs
	if resolved.nextChange != nil {
		until = min(until, *resolved.nextChange)
	}
	hold := digestArrival(recipient, now)
	hold.until, hold.receiving = until, resolved.mode
	return &hold, nil
}

func digestArrival(recipient digestRecipient, now uint64) digestHoldAdmission {
	var hold digestHoldAdmission
	if activity := recipient.activity(); activity != nil {
		phase := core.DigestPhase(activity.State)
		hold.phase = &phase
	}
	if recipient.currentUsage && recipient.state.Usage != nil {
		usage := recipient.state.Usage
		if core.ValidJSSafeInteger(usage.Tokens) && safeTime(usage.ObservedAtMs) && usage.ObservedAtMs <= now {
			hold.contextTokens, hold.contextObservedAt = &usage.Tokens, &usage.ObservedAtMs
		}
	}
	return hold
}

func insertDigestItem(r records, recipient core.IdentityID, id core.RequestID, kind core.DigestKind, source core.DigestSource, hold digestHoldAdmission, now uint64) error {
	_, err := r.exec(`INSERT INTO focus_items(identity_id,request_id,kind,source,created_at_ms,context_tokens_at_arrival,
		context_observed_at_ms,phase_at_arrival) VALUES(?,?,?,?,?,?,?,?)`,
		recipient, id, kind, source, now, hold.contextTokens, hold.contextObservedAt, hold.phase)
	return err
}

func holdOriginatorHint(r records, identity core.Identity, attempt core.RequestAttempt, kind core.HintKind, cal digestCalendar, now uint64) (bool, error) {
	source, label := core.DigestSourceTimeout, core.DigestKindFyi
	var actor *core.IdentityID
	if kind == core.HintReply {
		source, label = core.DigestSourceResult, core.DigestKindResult
		actor = attempt.Recipient
	}
	var held, quiet bool
	err := r.one(`SELECT EXISTS(SELECT 1 FROM focus_items WHERE identity_id=?1 AND request_id=?2 AND source=?3),
		?3='result' AND EXISTS(SELECT 1 FROM quiet_responses WHERE request_id=?2)`,
		identity.ID, attempt.RequestID, source).Scan(&held, &quiet)
	if err != nil || held {
		return held, err
	}
	recipient, err := digestRecipientEvidence(r, identity.ID)
	if err != nil {
		return false, err
	}
	if !quiet && recipient.memberQuestion() {
		return holdDueItem(r, identity.ID, attempt.RequestID, label, source, false, cal, now)
	}
	if actor != nil {
		person, err := digestIsUser(r, *actor)
		if err != nil || person && !quiet {
			return false, err
		}
	}
	if !quiet {
		policy, err := digestPolicy(r, identity.ID)
		if err != nil || policy == nil || now >= policy.UntilMs || matchesIdentity(attempt.Recipient, policy.OwnerID) {
			return false, err
		}
	}
	if err := insertDigestItem(r, identity.ID, attempt.RequestID, label, source, digestArrival(recipient, now), now); err != nil {
		return false, err
	}
	resolved, err := resolveDigestReceiving(r, &identity, cal, now)
	if err != nil || resolved.mode == "" {
		return true, err
	}
	return true, appendOrchJournal(r, core.OrchJournalEntry{
		RecordedAtMs: now,
		Subject:      core.OrchJournalSubject{Kind: core.OrchSubjectRequest, ID: string(attempt.RequestID)},
		ActorID:      actor, RecipientID: &identity.ID,
		Action: core.OrchActionDelay, Outcome: core.OrchOutcomeHeld, Reason: "receiving_hold",
		ConfigurationRevision: resolved.revision, TimeZone: resolved.zone,
		Sources: []core.OrchDecisionSource{{Field: core.OrchFieldReceiving, Source: resolved.source}},
	})
}

func recordIncomingDigestHold(r records, in core.PrepareRequest, hold digestHoldAdmission, now uint64) error {
	if err := insertDigestItem(r, *in.Recipient, in.RequestID, in.DeliveryPolicy.Kind, core.DigestSourceIncoming, hold, now); err != nil {
		return err
	}
	if hold.question {
		return markDigestDue(r, *in.Recipient, in.RequestID, core.DigestSourceIncoming)
	}
	if in.DeliveryPolicy.Priority == "low" {
		return nil
	}
	if hold.receiving != core.OrchReceivingUrgent && hold.receiving != core.OrchReceivingHold {
		return nil
	}
	class := digestOrdinaryClass
	if in.DeliveryPolicy.Urgent {
		class = digestUrgentClass
	}
	// Preserve the first hold time and any in-flight summary link. Only a new
	// class changes the marker while a different writer owns its membership.
	_, err := r.exec(`INSERT INTO orchestration_pending_wakes(identity_id,released_classes,released_at_ms) VALUES(?,?,?)
		ON CONFLICT(identity_id) DO UPDATE SET released_classes=(released_classes | excluded.released_classes)
		WHERE (released_classes | excluded.released_classes)<>released_classes`, *in.Recipient, class, now)
	return err
}

type digestRecipientState struct {
	Activity *launchActivity `json:"activity"`
	Usage    *struct {
		Tokens       uint64 `json:"tokens"`
		ObservedAtMs uint64 `json:"observedAtMs"`
	} `json:"usage"`
	NoStartupIdle *struct {
		Session string `json:"session"`
		PID     uint64 `json:"pid"`
		Start   string `json:"start"`
	} `json:"noStartupIdle"`
}

type digestRecipient struct {
	runnerWaiting     bool
	binding           *core.Binding
	driver            *core.DriverName
	rememberedDriver  *core.DriverName
	rememberedSession *string
	rawState          []byte
	state             digestRecipientState
	stateVersion      *uint16
	currentUsage      bool
}

func digestRecipientEvidence(r records, id core.IdentityID) (digestRecipient, error) {
	var recipient digestRecipient
	var err error
	recipient.binding, err = r.Bindings().FindByIdentity(id)
	if err != nil {
		return recipient, err
	}
	if b := recipient.binding; b != nil && b.Server.Host == core.BuiltinHost && b.Session.Runtime != nil {
		err = r.one(`SELECT EXISTS(SELECT 1 FROM identity_metadata WHERE identity_id=?1 AND key=?2 AND value='waiting')
 AND EXISTS(SELECT 1 FROM identity_metadata WHERE identity_id=?1 AND key=?3 AND value='true')`, id, core.MemberQuestionKey, core.MemberHeadlessKey).Scan(&recipient.runnerWaiting)
		if err != nil {
			return recipient, err
		}
	}
	err = r.one(`SELECT COALESCE(p.remembered_harness,p.preferred_harness,
		(SELECT driver FROM launch_observations l JOIN bindings b ON b.id=l.binding_id
		WHERE b.identity_id=?1 AND l.owner_pid=b.launch_owner_pid AND l.owner_start=b.launch_owner_start_identity)),
		p.remembered_harness,p.provider_session_id,p.driver_state,p.driver_state_version,p.remembered_harness IS NOT NULL AND p.stale_at_ms IS NULL AND p.resume_pending_at_ms IS NULL
		FROM identities i LEFT JOIN identity_session_preferences p ON p.identity_id=i.id WHERE i.id=?1`, id).
		Scan(&recipient.driver, &recipient.rememberedDriver, &recipient.rememberedSession, &recipient.rawState, &recipient.stateVersion, &recipient.currentUsage)
	if err != nil {
		return recipient, err
	}
	if recipient.rawState != nil && recipient.driver != nil && (*recipient.driver == "agy" || *recipient.driver == "pi") {
		if recipient.stateVersion == nil || readDriverState(&core.ResumeDriverState{Version: *recipient.stateVersion, JSON: string(recipient.rawState)}) == nil {
			return recipient, nil
		}
	}
	if recipient.rawState != nil && json.Unmarshal(recipient.rawState, &recipient.state) != nil {
		recipient.state = digestRecipientState{}
	}
	return recipient, nil
}

func (d digestRecipient) matchesSession(session string, pid uint64, start string) bool {
	if d.binding == nil || d.rememberedSession == nil {
		return false
	}
	b := d.binding.Session
	return b.Runtime != nil && b.ProviderSessionID != nil && *b.ProviderSessionID == session &&
		*d.rememberedSession == session && b.Runtime.PID == pid && b.Runtime.StartIdentity == start
}

func (d digestRecipient) activity() *launchActivity {
	a := d.state.Activity
	if a != nil && core.DigestPhase(a.State).Valid() && safeTime(a.SinceMs) && safeTime(a.LastActivityMs) &&
		a.LastActivityMs >= a.SinceMs && d.matchesSession(a.Session, a.PID, a.Start) {
		return a
	}
	return nil
}

func (d digestRecipient) canReportIdle() bool {
	if d.binding == nil {
		return true
	}
	if d.binding.Session.PlainProgram != nil {
		return false
	}
	if d.activity() != nil {
		return true
	}
	if d.driver == nil {
		return false
	}
	switch *d.driver {
	case core.DriverClaude, core.DriverCodex, "agy":
		return true
	case "pi":
		missing := d.state.NoStartupIdle
		return d.binding.Session.LaunchOwner != nil && (missing == nil || !d.matchesSession(missing.Session, missing.PID, missing.Start))
	default:
		return false
	}
}
