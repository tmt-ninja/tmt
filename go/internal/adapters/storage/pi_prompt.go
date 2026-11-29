package storage

import (
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (r bindingRows) ObservePiPrompt(event ports.PiPromptObservation) (bool, error) {
	if !safeTime(event.ObservedAtMs) || !safeTime(event.Runtime.PID) ||
		!validStart(event.Runtime.StartIdentity) || !validStart(event.Session) ||
		event.Prompt != nil && (len(*event.Prompt) == 0 || len(*event.Prompt) > 64*1024 || !utf8.ValidString(*event.Prompt)) {
		return false, nil
	}
	observation := ports.PiActivityObservation{
		Expected: event.Expected, PreferencesFingerprint: event.PreferencesFingerprint, Owner: event.Owner,
		Runtime: event.Runtime, Session: event.Session, Model: event.Model, ObservedAtMs: event.ObservedAtMs,
	}
	state, err := r.readPiActivityState(observation)
	if err != nil || state == nil {
		return false, err
	}
	// Pi has no provider turn ID. Its synchronous TurnStarted may replace an
	// earlier Working turn, but cannot overwrite newer activity.
	now := event.ObservedAtMs
	if previous := state.current(observation); previous != nil && now < previous.LastActivityMs {
		return false, nil
	}
	changed, err := r.writePiActivityState(observation, state, &launchActivity{
		Session: event.Session, PID: event.Runtime.PID, Start: event.Runtime.StartIdentity,
		State: "working", SinceMs: now, LastActivityMs: now,
	})
	if err != nil || !changed {
		return false, err
	}
	if event.Prompt == nil {
		_, err := beginPiPromptBatch(r.records, event)
		return err == nil, err
	}
	err = applyPiPromptInputs(r.records, event)
	return err == nil, err
}

func beginPiPromptBatch(r records, event ports.PiPromptObservation) (string, error) {
	id := event.Expected.IdentityID
	batch, err := newStorageUUID()
	if err != nil {
		return "", err
	}
	if _, err := r.exec("UPDATE capture_batches SET closed_ms=?2 WHERE identity_id=?1 AND closed_ms IS NULL",
		id, event.ObservedAtMs); err != nil {
		return "", err
	}
	_, err = r.exec(`INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,created_ms)
		VALUES(?,?,?,'pi',?,?,?,?)`, batch, id, event.Expected.ID, event.Session, event.Runtime.PID,
		event.Runtime.StartIdentity, event.ObservedAtMs)
	// NOT PORTED (#6938, GO1-05): native capture batch retention.
	return batch, err
}

func applyPiPromptInputs(r records, event ports.PiPromptObservation) error {
	id, now, prompt := event.Expected.IdentityID, event.ObservedAtMs, *event.Prompt
	bound, err := bindUncorrelatedPassthroughPrompt(r, id, event.Session, prompt, now)
	if err != nil {
		return err
	}
	opened, err := openPromptRequestTurns(r, id, now)
	if err != nil {
		return err
	}
	batch, err := beginPiPromptBatch(r, event)
	if err != nil {
		return err
	}
	if err := attachPromptInputs(r, id, batch, now); err != nil {
		return err
	}
	if !bound && event.KeepOwner != nil && core.HasKeepPromptPrefix(prompt) {
		if err := reservePromptKeep(r, *event.KeepOwner, batch, now); err != nil {
			return err
		}
	}
	if err := confirmDigestPromptInputs(r, id, batch, prompt, now); err != nil {
		return err
	}
	if err := endDigestContinuation(r, id, now); err != nil {
		return err
	}
	if opened {
		return openUnmeasuredWakeTurn(r, id, now)
	}
	return nil
}

func bindUncorrelatedPassthroughPrompt(r records, id core.IdentityID, session, prompt string, now uint64) (bool, error) {
	// A native new turn without a provider ID overtakes every earlier bound
	// capture for this identity. Pending matches still bind FIFO.
	if _, err := r.exec(`UPDATE request_passthrough SET state='no_answer',settled_at_ms=?2
		WHERE state='bound' AND request_id IN
			(SELECT request_id FROM request_attempts WHERE recipient_identity_id=?1)`, id, now); err != nil {
		return false, err
	}
	request, err := oldestMatchingPassthroughPrompt(r, id, prompt, now)
	if err != nil || request == "" {
		return false, err
	}
	return affectedOne(r.exec(`UPDATE request_passthrough SET state='bound',bound_session=?,bound_turn=NULL,bound_at_ms=?
		WHERE request_id=? AND state='pending'`, session, now, request))
}

var promptNewlines = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func normalizedPassthroughPrompt(text string) string {
	return strings.TrimSpace(delivery.PaneInputText(promptNewlines.Replace(text)))
}

func oldestMatchingPassthroughPrompt(r records, id core.IdentityID, prompt string, now uint64) (core.RequestID, error) {
	wanted := normalizedPassthroughPrompt(prompt)
	if wanted == "" {
		return "", nil
	}
	rows, err := r.query(`SELECT p.request_id,a.message_text FROM request_passthrough p
		JOIN request_attempts a ON a.request_id=p.request_id
		WHERE a.recipient_identity_id=? AND p.state='pending' AND p.delivered_at_ms>=?
		ORDER BY p.delivered_at_ms,p.request_id`, id, now-min(now, core.DeliveryBindWindowMs))
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var request core.RequestID
		var text *string
		if err := rows.Scan(&request, &text); err != nil {
			return "", err
		}
		if text != nil && normalizedPassthroughPrompt(*text) == wanted {
			return request, rows.Err()
		}
	}
	return "", rows.Err()
}

func openPromptRequestTurns(r records, id core.IdentityID, now uint64) (bool, error) {
	result, err := r.exec(`INSERT INTO request_turns(request_id,started_ms)
		SELECT a.request_id,?2 FROM request_attempts a
		WHERE a.recipient_identity_id=?1 AND a.route_kind='inbox' AND a.request_kind='request'
			AND a.wake_state='sent' AND a.withdrawn_at_ms IS NULL AND a.prepared_at_ms BETWEEN ?3 AND ?2
			AND NOT EXISTS (SELECT 1 FROM request_responses f WHERE f.request_id=a.request_id)
			AND NOT EXISTS (SELECT 1 FROM request_passthrough p WHERE p.request_id=a.request_id)
			AND NOT EXISTS (SELECT 1 FROM request_turns t WHERE t.request_id=a.request_id)`,
		id, now, now-min(now, core.DeliveryTurnWindowMs))
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count > 0, err
}

func openUnmeasuredWakeTurn(r records, id core.IdentityID, now uint64) error {
	// With no consented start sample, the native baseline is NULL.
	if _, err := r.exec(`UPDATE wake_turns SET ended_ms=MAX(?2,started_ms),measured=0
		WHERE identity_id=?1 AND ended_ms IS NULL`, id, now); err != nil {
		return err
	}
	_, err := r.exec(`INSERT INTO wake_turns(identity_id,started_ms) VALUES(?,?) ON CONFLICT DO NOTHING`, id, now)
	return err
}

func attachPromptInputs(r records, id core.IdentityID, batch string, now uint64) error {
	const selected = `SELECT a.request_id FROM request_attempts a WHERE a.recipient_identity_id=?1 AND (
		EXISTS (SELECT 1 FROM request_passthrough p WHERE p.request_id=a.request_id AND p.state='bound' AND p.bound_at_ms=?2)
		OR EXISTS (SELECT 1 FROM request_turns t WHERE t.request_id=a.request_id AND t.started_ms=?2))`
	if _, err := r.exec(`INSERT INTO capture_entries(identity_id,batch_id,kind,request_id,source,delivery,created_ms)
		SELECT ?1,?3,'input',request_id,'incoming','delivered',?2 FROM (`+selected+`
		ORDER BY a.prepared_at_ms,a.request_id) WHERE true ON CONFLICT DO NOTHING`, id, now, batch); err != nil {
		return err
	}
	_, err := r.exec(`UPDATE capture_entries SET batch_id=?3
		WHERE identity_id=?1 AND kind='input' AND source='incoming' AND request_id IN (`+selected+`)`, id, now, batch)
	return err
}

func reservePromptKeep(r records, owner core.IdentityID, batch string, now uint64) error {
	const keepLimit = 64
	_, err := r.exec(`UPDATE capture_batches SET kept_owner_identity_id=?1
		WHERE id=?4 AND closed_ms IS NULL
			AND EXISTS (SELECT 1 FROM identities i JOIN identity_metadata m ON m.identity_id=i.id
				WHERE i.id=?1 AND i.retired_at_ms IS NULL AND m.key='user' AND m.value='true')
			AND NOT EXISTS (SELECT 1 FROM capture_entries e WHERE e.batch_id=?4 AND e.kind='input')
			AND (
				(SELECT COUNT(*) FROM request_attempts a
					WHERE a.originator_identity_id=?1 AND a.keep_reply=1 AND a.keep_removed=0 AND (
						EXISTS (SELECT 1 FROM request_responses f WHERE f.request_id=a.request_id)
						OR EXISTS (SELECT 1 FROM recent_responses f WHERE f.sequence=a.kept_capture_sequence)
						OR (a.withdrawn_at_ms IS NULL AND a.response_submitted_at_ms IS NULL
							AND a.status IN ('sending','sent','queued','uncertain')
							AND (a.expires_at_ms>?2 OR a.prepared_at_ms>?3)
							AND NOT EXISTS (SELECT 1 FROM request_passthrough p WHERE p.request_id=a.request_id
								AND p.state IN ('answered','no_answer')))))
				+ (SELECT COUNT(*) FROM recent_responses WHERE kept_owner_identity_id=?1)
				+ (SELECT COUNT(*) FROM capture_batches WHERE kept_owner_identity_id=?1 AND closed_ms IS NULL)
			) < ?5`, owner, now, int64(now)-core.ResponseAcceptanceWindowMs, batch, keepLimit)
	return err
}

func confirmDigestPromptInputs(r records, id core.IdentityID, batch, prompt string, now uint64) error {
	confirmed, err := scanRows(r, `UPDATE focus_checklists AS c SET confirmed_at_ms=?3
		WHERE c.identity_id=?1 AND c.projection='full' AND c.state='delivered'
			AND c.opportunity='idle' AND c.confirmed_at_ms IS NULL
			AND EXISTS (SELECT 1 FROM focus_items i WHERE i.checklist_id=c.id AND instr(?2,i.request_id)>0)
		RETURNING id`, func(row scanner) (string, error) {
		var checklist string
		err := row.Scan(&checklist)
		return checklist, err
	}, id, prompt, now)
	if err != nil {
		return err
	}
	for _, checklist := range confirmed {
		if _, err := r.exec(`UPDATE capture_entries SET batch_id=?3 WHERE identity_id=?1 AND checklist_id=?2 AND kind='input'`,
			id, checklist, batch); err != nil {
			return err
		}
	}
	return nil
}
