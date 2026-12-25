package storage

import (
	"encoding/json/v2"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

var errDeliveryEvidence = errors.New("invalid stored delivery evidence")

// Each projector belongs to one read snapshot, or to the read portion of a
// write before its first mutation. Cached recipient evidence is never reused
// after a write or across transactions.
type deliveryProjector struct {
	r          records
	calendar   digestCalendar
	digest     digestEligibilityReader
	now        uint64
	recipients map[core.IdentityID]deliveryRecipient
	heldTurns  map[core.IdentityID]map[heldTurn]bool
	persons    map[core.IdentityID]bool
	// page is what one read found of a whole page of messages. Nothing more
	// is asked for what a message of it does not have.
	page map[core.RequestID]deliveryRows
}

// deliveryRows are a message's wake and which other rows it has.
type deliveryRows struct {
	wake                              requestWake
	passthrough, turn, talkHeld, held bool
	// special: not an ordinary message, which alone can be sent early.
	special bool
}

type deliveryRecipient struct {
	identity      *core.Identity
	person        bool
	activity      *core.DeliveryActivity
	refusal       string
	recovery      string
	holdRead      bool
	effectiveRead bool
	holdUntil     uint64
	legacyMaxHold *uint64
	maxHold       *uint64
	oldestHeld    *uint64
}

func (p *deliveryProjector) project(attempt core.RequestAttempt) (core.DeliveryView, error) {
	facts := core.DeliveryFacts{Attempt: attempt}
	var err error
	facts.Answer, err = p.readAnswer(attempt)
	if err != nil {
		return core.DeliveryView{}, err
	}
	if facts.Answer != core.DeliveryNoAnswer && facts.Answer != core.DeliveryNoTurnStarted {
		return core.ProjectDelivery(facts, p.now), nil
	}
	rows, known := p.page[attempt.RequestID]
	if !known {
		if rows.wake, err = readRequestWake(p.r, attempt.RequestID); err != nil {
			return core.DeliveryView{}, err
		}
		if err := p.r.one("SELECT EXISTS(SELECT 1 FROM orchestration_talk_holds WHERE request_id=?)", attempt.RequestID).
			Scan(&rows.talkHeld); err != nil {
			return core.DeliveryView{}, err
		}
	}
	facts.Wake, facts.TalkHeld = rows.wake.observed(p.now), rows.talkHeld
	if !known || rows.turn {
		if err := p.readTurn(&facts); err != nil {
			return core.DeliveryView{}, err
		}
	}
	if attempt.Recipient != nil && (!known || rows.held) {
		facts.Hold, facts.HeldAtMs, err = readDeliveryHold(p.r, *attempt.Recipient, attempt.RequestID)
		if err != nil {
			return core.DeliveryView{}, err
		}
	}
	return p.projectFacts(facts)
}

// readTyped is the person's own text that waits for its prompt event, nil for
// any other message and for an agent whose silence says nothing.
func (p *deliveryProjector) readTyped(id core.RequestID) (*core.DeliveryTyped, error) {
	if rows, known := p.page[id]; known && !rows.passthrough {
		return nil, nil
	}
	var typed core.DeliveryTyped
	var driver core.DriverName
	var opening *string
	err := p.r.one(`SELECT p.delivered_at_ms,s.remembered_harness,substr(a.message_text,1,128)
		FROM request_passthrough p JOIN request_attempts a ON a.request_id=p.request_id
		JOIN identity_session_preferences s ON s.identity_id=a.recipient_identity_id
		WHERE p.request_id=? AND p.state='pending' AND p.records_reply=0 AND s.remembered_harness IS NOT NULL`, id).
		Scan(&typed.AtMs, &driver, &opening)
	if isNoRows(err) || err == nil && !driver.JoinsTypedTexts() {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	typed.Command = opening != nil && core.ProviderCommand(*opening)
	return &typed, nil
}

func (p *deliveryProjector) projectFacts(facts core.DeliveryFacts) (core.DeliveryView, error) {
	if facts.Answer == core.DeliveryNoAnswer || facts.Answer == core.DeliveryNoTurnStarted {
		var err error
		if facts.Typed, err = p.readTyped(facts.Attempt.RequestID); err != nil {
			return core.DeliveryView{}, err
		}
		if facts.Typed != nil && facts.Wake == core.WakeSent {
			facts.Answer = core.DeliveryNoAnswer
		}
	}
	if facts.Answer == core.DeliveryNoAnswer && facts.Attempt.Recipient != nil {
		if err := p.addRecipientFacts(&facts, *facts.Attempt.Recipient); err != nil {
			return core.DeliveryView{}, err
		}
	}
	view := core.ProjectDelivery(facts, p.now)
	if view.CanSendNow {
		// Only what ReleaseSendNow takes is called sendable.
		var err error
		view.CanSendNow, err = p.sendNowOpen(facts.Attempt)
		return view, err
	}
	return view, nil
}

func (p *deliveryProjector) sendNowOpen(attempt core.RequestAttempt) (bool, error) {
	if attempt.Kind != core.RequestKindRequest || attempt.Route.Kind != core.RequestRouteInbox || !liveWakeRequest(attempt, p.now) {
		return false, nil
	}
	if rows, known := p.page[attempt.RequestID]; known {
		return !rows.special, nil
	}
	policy, err := deliveryPolicy(p.r, attempt.RequestID)
	return policy.ordinary(), err
}

func (p *deliveryProjector) readTurn(facts *core.DeliveryFacts) error {
	var ended *uint64
	err := p.r.one("SELECT started_ms,ended_ms FROM request_turns WHERE request_id=?", facts.Attempt.RequestID).
		Scan(&facts.TurnStartedMs, &ended)
	if isNoRows(err) {
		return nil
	}
	facts.TurnEnded = ended != nil
	return err
}

func (p *deliveryProjector) addRecipientFacts(facts *core.DeliveryFacts, id core.IdentityID) error {
	var err error
	recipient, found := p.recipients[id]
	if !found {
		recipient, err = readDeliveryRecipient(p.r, id, p.now)
		if err != nil {
			return err
		}
	}
	var senderPerson bool
	if facts.Hold == core.DeliveryHoldOpen && !recipient.person {
		if facts.Attempt.Originator.IdentityID != nil {
			sender := *facts.Attempt.Originator.IdentityID
			if senderPerson, found = p.persons[sender]; !found {
				if senderPerson, err = digestIsUser(p.r, sender); err != nil {
					return err
				}
				if p.persons == nil {
					p.persons = make(map[core.IdentityID]bool)
				}
				p.persons[sender] = senderPerson
			}
		}
		if err := p.readHoldLimits(id, &recipient, !senderPerson); err != nil {
			return err
		}
	}
	if p.recipients == nil {
		p.recipients = make(map[core.IdentityID]deliveryRecipient)
	}
	p.recipients[id] = recipient
	facts.RecipientPerson, facts.Activity = recipient.person, recipient.activity
	facts.RecipientStartRefusal, facts.RecipientRecovery = recipient.refusal, recipient.recovery
	if recipient.identity != nil {
		facts.RecipientName = string(recipient.identity.Name)
	}
	if facts.Hold == core.DeliveryHoldOpen {
		facts.OldestHeldAtMs, facts.MaxHoldMs = recipient.oldestHeld, recipient.maxHold
		if senderPerson {
			facts.MaxHoldMs = recipient.legacyMaxHold
		}
	}
	return nil
}

func (p *deliveryProjector) readHoldLimits(id core.IdentityID, recipient *deliveryRecipient, effective bool) error {
	if !recipient.holdRead {
		if err := p.readLegacyHold(id, recipient); err != nil {
			return err
		}
	}
	if effective && !recipient.effectiveRead && recipient.identity != nil && p.now < recipient.holdUntil {
		resolved, err := resolveDigestReceiving(p.r, recipient.identity, p.calendar, p.now)
		if err != nil {
			return err
		}
		switch resolved.mode {
		case core.OrchReceivingBatch:
			recipient.maxHold = &resolved.intervalMs
		case core.OrchReceivingDirect, core.OrchReceivingUrgent, core.OrchReceivingHold:
			recipient.maxHold = nil
		}
		recipient.effectiveRead = true
	}
	return nil
}

func (p *deliveryProjector) readLegacyHold(id core.IdentityID, recipient *deliveryRecipient) error {
	priorities, err := p.digest.hasPriorities(p.r)
	if err != nil {
		return err
	}
	held, err := readDigestHeld(p.r, id, priorities, p.now)
	if err != nil {
		return err
	}
	recipient.oldestHeld = held.oldest
	legacy, err := digestPolicy(p.r, id)
	if err != nil {
		return err
	}
	if legacy != nil {
		recipient.holdUntil = legacy.UntilMs
		recipient.legacyMaxHold, recipient.maxHold = legacy.MaxHoldMs, legacy.MaxHoldMs
	}
	recipient.holdRead = true
	return nil
}

func readDeliveryRecipient(r records, id core.IdentityID, now uint64) (deliveryRecipient, error) {
	var out deliveryRecipient
	var err error
	out.identity, err = (identityRows{r}).FindByID(id)
	if err != nil || out.identity == nil {
		return out, err
	}
	out.person, err = digestIsUser(r, id)
	if err != nil {
		return out, err
	}
	evidence, err := digestRecipientEvidence(r, id)
	if err != nil {
		return out, err
	}
	if activity := wakeActivity(evidence); activity != nil {
		out.activity = &core.DeliveryActivity{Phase: core.DigestPhase(activity.State), SinceMs: activity.SinceMs}
	}
	if evidence.binding != nil {
		out.refusal, out.recovery, err = readDeliveryRefusal(r, *out.identity, evidence, now)
	}
	return out, err
}

func readDeliveryRefusal(r records, identity core.Identity, evidence digestRecipient, now uint64) (string, string, error) {
	if raw := evidence.binding.Session.StartRefusal; raw != nil {
		var refusal struct {
			Driver  string  `json:"driver"`
			Session string  `json:"session"`
			Reason  string  `json:"reason"`
			AtMs    *uint64 `json:"atMs"`
		}
		if err := json.Unmarshal([]byte(*raw), &refusal, json.RejectUnknownMembers(true)); err != nil ||
			!validResumeToken(refusal.Driver) || !validStart(refusal.Session) || refusal.AtMs == nil || !core.ValidJSSafeInteger(*refusal.AtMs) {
			return "", "", errDeliveryEvidence
		}
		switch refusal.Reason {
		case "driver_mismatch", "previous_session_live", "previous_session_unknown", "private_process_unverified",
			"shared_runtime", "pane_process", "admission_refused", "session_not_learned":
			return refusal.Reason, "", nil
		default:
			return "", "", errDeliveryEvidence
		}
	}
	var driver core.DriverName
	var status string
	var step, reason *string
	err := r.one(`SELECT driver,status,step,reason FROM launch_observations
		WHERE binding_id=? AND expires_at_ms>? ORDER BY created_at_ms DESC,owner_pid DESC,owner_start DESC LIMIT 1`,
		evidence.binding.ID, now).Scan(&driver, &status, &step, &reason)
	if isNoRows(err) || err == nil && (status == "admitted" || step == nil || reason == nil) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	recovery := "Exit the agent in its pane, then start it again with tmt run in that pane."
	if evidence.rememberedSession != nil && evidence.driver != nil && *evidence.driver == driver {
		recovery = "Exit the agent in its pane, then run: tmt resume -- " + string(identity.ID)
	} else if driver.Valid() {
		command := "Exit the agent in its pane, then run: tmt run -- " + core.CommandWord(string(identity.Name)) + " " + string(driver)
		if len(command) <= 256 {
			recovery = command
		}
	}
	if len("session not bound · ")+len(recovery) > 256 {
		recovery = "Inspect the recipient and its next step: tmt identity show " + string(identity.ID)
	}
	return "session_not_learned", recovery, nil
}

func (p *deliveryProjector) readAnswer(attempt core.RequestAttempt) (core.DeliveryAnswer, error) {
	if attempt.ResponseSubmittedAtMs != nil {
		return core.DeliveryFinalAnswer, nil
	}
	if rows, known := p.page[attempt.RequestID]; known && !rows.passthrough {
		return core.DeliveryNoAnswer, nil
	}
	var state string
	var delivered uint64
	var bound *uint64
	var folded bool
	var refusal *string
	err := p.r.one("SELECT state,delivered_at_ms,bound_at_ms,folded,reply_refusal FROM request_passthrough WHERE request_id=?", attempt.RequestID).
		Scan(&state, &delivered, &bound, &folded, &refusal)
	if isNoRows(err) {
		return core.DeliveryNoAnswer, nil
	}
	if err != nil {
		return core.DeliveryNoAnswer, err
	}
	if state, err = p.heldTurnState(attempt.RequestID, state, bound); err != nil {
		return core.DeliveryNoAnswer, err
	}
	return deliveryAnswer(state, delivered, bound, folded, refusal, p.now)
}

// heldTurnState is the state of a capture that an older hook released because
// it took text typed during the turn for a new turn: answered by the turn's
// later final, else still bound to it.
func (p *deliveryProjector) heldTurnState(id core.RequestID, state string, bound *uint64) (string, error) {
	if state != "no_answer" || bound == nil {
		return state, nil
	}
	held, answer, err := p.readHeldTurn(id)
	switch {
	case err != nil || !held:
		return state, err
	case answer != nil:
		return "answered", nil
	default:
		return "bound", nil
	}
}

// Such a release settles the typed message within moments of folding it, and
// every earlier message of that turn at the same time.
const heldTurnReleaseMs = 5000

// heldTurn is one such release: every message of the turn has both values.
type heldTurn struct {
	session string
	settled uint64
}

const heldTurnsSQL = `SELECT DISTINCT p.bound_session,p.settled_at_ms
	FROM request_attempts a INDEXED BY request_history_recipient CROSS JOIN request_passthrough p ON p.request_id=a.request_id
	WHERE a.recipient_identity_id=?1 AND p.folded=1 AND p.state='no_answer' AND p.bound_turn IS NULL
		AND p.settled_at_ms-p.bound_at_ms<=?2`

// recipientHeldTurns walks the recipient's messages, so one read does it once.
func (p *deliveryProjector) recipientHeldTurns(recipient core.IdentityID) (map[heldTurn]bool, error) {
	if turns, ok := p.heldTurns[recipient]; ok {
		return turns, nil
	}
	rows, err := p.r.query(heldTurnsSQL, recipient, heldTurnReleaseMs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	turns := map[heldTurn]bool{}
	for rows.Next() {
		var turn heldTurn
		if err := rows.Scan(&turn.session, &turn.settled); err != nil {
			return nil, err
		}
		turns[turn] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if p.heldTurns == nil {
		p.heldTurns = map[core.IdentityID]map[heldTurn]bool{}
	}
	p.heldTurns[recipient] = turns
	return turns, nil
}

func (p *deliveryProjector) readHeldTurn(id core.RequestID) (bool, *core.RequestHistoryPassthroughAnswer, error) {
	var recipient core.IdentityID
	var turn heldTurn
	err := p.r.one(`SELECT a.recipient_identity_id,p.bound_session,p.settled_at_ms FROM request_passthrough p
		JOIN request_attempts a ON a.request_id=p.request_id
		WHERE p.request_id=? AND p.state='no_answer' AND p.bound_session IS NOT NULL AND p.bound_turn IS NULL
			AND a.recipient_identity_id IS NOT NULL`, id).Scan(&recipient, &turn.session, &turn.settled)
	if isNoRows(err) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	turns, err := p.recipientHeldTurns(recipient)
	if err != nil || !turns[turn] {
		return false, nil, err
	}
	var answer core.RequestHistoryPassthroughAnswer
	var sequence uint64
	err = p.r.one(`SELECT sequence,substr(text,1,2048),provider,truncated OR length(text)>2048,ended_ms FROM recent_responses
		WHERE identity_id=? AND session_id=? AND ended_ms>=? AND ordinary_dropped=0 ORDER BY sequence LIMIT 1`, recipient, turn.session, turn.settled).
		Scan(&sequence, &answer.Text, &answer.Provider, &answer.Truncated, &answer.EndedMs)
	if isNoRows(err) {
		return true, nil, nil
	}
	answer.ResponseSequence = &sequence
	return true, &answer, err
}

func deliveryAnswer(state string, delivered uint64, bound *uint64, folded bool, refusal *string, now uint64) (core.DeliveryAnswer, error) {
	switch state {
	case "answered":
		if refusal != nil {
			return core.DeliveryReplyNotRecorded, nil
		}
		if folded {
			return core.DeliveryFoldedAnswer, nil
		}
		return core.DeliveryTurnAnswer, nil
	case "pending":
		if now-min(now, delivered) <= core.DeliveryBindWindowMs {
			return core.DeliveryNoAnswer, nil
		}
	case "bound":
		if bound != nil && now-min(now, *bound) <= core.DeliveryTurnWindowMs {
			return core.DeliveryNoAnswer, nil
		}
	case "no_answer":
	default:
		return core.DeliveryNoAnswer, errDeliveryEvidence
	}
	if bound != nil {
		return core.DeliveryTurnNoAnswer, nil
	}
	return core.DeliveryNoTurnStarted, nil
}

func readDeliveryHold(r records, recipient core.IdentityID, id core.RequestID) (core.DeliveryHold, uint64, error) {
	var since uint64
	var state *core.DigestState
	var opportunity *core.DigestOpportunity
	var confirmed *uint64
	err := r.one(`SELECT i.created_at_ms,c.state,c.opportunity,c.confirmed_at_ms FROM focus_items i
		LEFT JOIN focus_checklists c ON c.id=i.checklist_id
		WHERE i.identity_id=? AND i.request_id=? AND i.source='incoming'`, recipient, id).
		Scan(&since, &state, &opportunity, &confirmed)
	if isNoRows(err) {
		return core.DeliveryHoldNone, 0, nil
	}
	if err != nil {
		return core.DeliveryHoldNone, 0, err
	}
	return deliveryHold(since, state, opportunity, confirmed)
}

func deliveryHold(since uint64, state *core.DigestState, opportunity *core.DigestOpportunity, confirmed *uint64) (core.DeliveryHold, uint64, error) {
	switch {
	case state == nil || *state == core.DigestStateDefinitelyUnsent:
		return core.DeliveryHoldOpen, since, nil
	case *state == core.DigestStateClaimed:
		return core.DeliveryHoldClaimed, since, nil
	case *state == core.DigestStateDelivered:
		if opportunity != nil && *opportunity == core.DigestOpportunityIdle && confirmed == nil {
			return core.DeliveryHoldUnconfirmed, since, nil
		}
		return core.DeliveryHoldDelivered, since, nil
	case *state == core.DigestStateUncertain:
		return core.DeliveryHoldUnconfirmed, since, nil
	default:
		return core.DeliveryHoldNone, 0, errDeliveryEvidence
	}
}

func wakeActivity(evidence digestRecipient) *launchActivity {
	if !evidence.supportsDigestIdle() {
		return nil
	}
	return evidence.activity()
}
