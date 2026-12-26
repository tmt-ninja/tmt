package storage

import (
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

// promptBoundary is the already-admitted first event of a turn.
type promptBoundary struct {
	binding core.Binding
	driver  core.DriverName
	runtime core.ProcessIncarnation
	session string
	turn    *string
	now     uint64
	// running is the turn this prompt met, from a provider that reports text
	// typed during a turn as a prompt without a turn ID. Nil otherwise.
	running *launchActivity
	// read is when this event's own usage reading that holds a consumption
	// was taken, nil without one.
	read *uint64
}

func beginPromptBatch(r records, boundary promptBoundary) (string, error) {
	id := boundary.binding.IdentityID
	var batch string
	var err error
	if boundary.driver == core.DriverCodex {
		batch, err = codexBatchID(r, boundary.binding.ID, boundary.runtime, boundary.session, boundary.turn, boundary.now)
	} else {
		batch, err = newStorageUUID()
	}
	if err != nil {
		return "", err
	}
	if _, err := r.exec("UPDATE capture_batches SET closed_ms=?2 WHERE identity_id=?1 AND closed_ms IS NULL",
		id, boundary.now); err != nil {
		return "", err
	}
	if _, err := r.exec(`INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,provider_turn,created_ms)
		VALUES(?,?,?,?,?,?,?,?,?)`, batch, id, boundary.binding.ID, boundary.driver, boundary.session, boundary.runtime.PID,
		boundary.runtime.StartIdentity, boundary.turn, boundary.now); err != nil {
		return "", err
	}
	return batch, pruneCaptureTimeline(r, id, boundary.now)
}

// runsTurn says that this prompt met a turn of the same session.
func (b promptBoundary) runsTurn() bool {
	return b.running != nil && b.running.State == string(core.DigestPhaseWorking) && b.running.Session == b.session
}

// openPromptBatch is the batch of the turn that runs, "" without one.
func openPromptBatch(r records, id core.IdentityID) (string, error) {
	var batch string
	err := r.one("SELECT id FROM capture_batches WHERE identity_id=? AND closed_ms IS NULL", id).Scan(&batch)
	if isNoRows(err) {
		return "", nil
	}
	return batch, err
}

func recordPromptBoundary(r records, boundary promptBoundary, prompt *string, keepOwner *core.IdentityID) error {
	return recordPromptInBatch(r, boundary, prompt, keepOwner, "")
}

func recordPromptInBatch(r records, boundary promptBoundary, prompt *string, keepOwner *core.IdentityID, batch string) error {
	if prompt == nil {
		_, err := beginPromptBatch(r, boundary)
		return err
	}
	id, now := boundary.binding.IdentityID, boundary.now
	bound, err := joinRunningTurn(r, boundary, *prompt)
	if plain, marked := withoutPasteMarks(*prompt); err == nil && !bound && marked {
		bound, err = joinRunningTurn(r, boundary, plain)
	}
	var continues bool
	if err == nil && !bound && boundary.driver.JoinsTypedTexts() && boundary.runsTurn() {
		bound, continues, err = continueRunningTurn(r, boundary, *prompt)
	}
	if err == nil && !bound && !continues {
		bound, err = bindPassthroughPrompt(r, boundary.driver, id, boundary.session, boundary.turn, *prompt, now)
	}
	if err != nil {
		return err
	}
	opened, err := openPromptRequestTurns(r, id, now)
	if err != nil {
		return err
	}
	if continues {
		batch, err = openPromptBatch(r, id)
	}
	if err == nil && batch == "" {
		batch, err = beginPromptBatch(r, boundary)
	}
	if err != nil {
		return err
	}
	if err := attachPromptInputs(r, id, batch, now); err != nil {
		return err
	}
	if !bound && keepOwner != nil && core.HasKeepPromptPrefix(*prompt) {
		if err := reservePromptKeep(r, *keepOwner, batch, now); err != nil {
			return err
		}
	}
	if err := confirmDigestPromptInputs(r, id, batch, *prompt, now); err != nil {
		return err
	}
	if err := endDigestContinuation(r, id, now); err != nil {
		return err
	}
	if opened {
		return openWakeTurn(r, id, now, boundary.read)
	}
	return nil
}

// It starts from the few open messages, not from the recipient's history.
const runningTurnMessagesSQL = `SELECT p.request_id,COALESCE(p.prompt_text,a.message_text)
	FROM request_passthrough p INDEXED BY request_passthrough_open CROSS JOIN request_attempts a ON a.request_id=p.request_id
	WHERE p.state IN ('pending','bound') AND p.delivered_at_ms>=?2 AND a.recipient_identity_id=?1
		AND (p.state='bound' AND p.folded=1 AND p.bound_session=?3
			OR p.state='pending' AND COALESCE(a.sending_at_ms,a.prepared_at_ms)>=?4)
	ORDER BY p.delivered_at_ms DESC,p.request_id`

// joinRunningTurn recognizes a message that was typed while a turn runs. Its
// prompt event is not a new turn: that turn's final still answers this message
// and the ones before it, so nothing is released.
func joinRunningTurn(r records, boundary promptBoundary, prompt string) (bool, error) {
	running := boundary.running
	wanted := normalizedPassthroughPrompt(prompt)
	if !boundary.runsTurn() || wanted == "" {
		return false, nil
	}
	// The event and the sender's own settlement race, so the message may
	// already be folded into the turn or still be pending.
	rows, err := r.query(runningTurnMessagesSQL, boundary.binding.IdentityID,
		boundary.now-min(boundary.now, core.DeliveryBindWindowMs), boundary.session, running.SinceMs)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var request core.RequestID
	for request == "" && rows.Next() {
		var id core.RequestID
		var text *string
		if err := rows.Scan(&id, &text); err != nil {
			return false, err
		}
		if text != nil && normalizedPassthroughPrompt(*text) == wanted {
			request = id
		}
	}
	if err := rows.Err(); err != nil || request == "" {
		return false, err
	}
	if err := rows.Close(); err != nil {
		return false, err
	}
	_, err = r.exec(`UPDATE request_passthrough SET state='bound',bound_session=?,bound_turn=?,bound_at_ms=?,folded=1
		WHERE request_id=? AND state='pending'`, boundary.session, boundary.turn, boundary.now, request)
	return true, err
}

// continueRunningTurn recognizes the other prompts that a turn takes in while it
// runs: a report of the provider to itself, and texts that TMT typed. The turn
// goes on, so nothing is released. Text typed by hand still starts a new turn.
func continueRunningTurn(r records, boundary promptBoundary, prompt string) (bound, continues bool, err error) {
	if isProviderNotice(prompt) {
		return false, true, nil
	}
	typed, err := readTypedPrompt(r, boundary.binding.IdentityID, prompt, boundary.now)
	if err != nil || typed == nil {
		return false, false, err
	}
	for _, request := range typed.messages {
		if _, err := r.exec(`UPDATE request_passthrough SET state='bound',bound_session=?,bound_at_ms=?,folded=1
			WHERE request_id=? AND state='pending'`, boundary.session, boundary.now, request); err != nil {
			return false, false, err
		}
	}
	return len(typed.messages) != 0, true, nil
}

func bindPassthroughPrompt(r records, driver core.DriverName, id core.IdentityID, session string, turn *string, prompt string, now uint64) (bool, error) {
	// Native release_unseen_ends first releases captures whose session or
	// age rules out a matching end, then captures overtaken by this turn.
	const recipient = "request_id IN (SELECT request_id FROM request_attempts WHERE recipient_identity_id=?1)"
	if _, err := r.exec(`UPDATE request_passthrough SET state='no_answer',settled_at_ms=?3
		WHERE state='bound' AND `+recipient+` AND (bound_session<>?2 OR bound_at_ms<?4)`,
		id, session, now, now-min(now, core.DeliveryTurnWindowMs)); err != nil {
		return false, err
	}
	if _, err := r.exec(`UPDATE request_passthrough SET state='no_answer',settled_at_ms=?3
		WHERE state='bound' AND `+recipient+` AND bound_session=?2 AND (?4 IS NULL OR bound_turn IS NULL OR bound_turn<>?4)`,
		id, session, now, turn); err != nil {
		return false, err
	}
	if turn != nil {
		var bound bool
		if err := r.one(`SELECT EXISTS(SELECT 1 FROM request_passthrough
			WHERE state IN ('bound','answered','no_answer') AND bound_session=? AND bound_turn=?)`, session, *turn).Scan(&bound); err != nil || bound {
			return false, err
		}
	}
	requests, err := matchingPassthroughPrompts(r, driver, id, prompt, now)
	if plain, marked := withoutPasteMarks(prompt); err == nil && len(requests) == 0 && marked {
		requests, err = matchingPassthroughPrompts(r, driver, id, plain, now)
	}
	if err != nil {
		return false, err
	}
	if len(requests) == 0 && driver.JoinsTypedTexts() {
		typed, err := readTypedPrompt(r, id, prompt, now)
		if err != nil {
			return false, err
		}
		if typed != nil {
			requests = typed.messages
		}
	}
	for _, request := range requests {
		ok, err := affectedOne(r.exec(`UPDATE request_passthrough SET state='bound',bound_session=?,bound_turn=?,bound_at_ms=?
			WHERE request_id=? AND state='pending'`, session, turn, now, request))
		if err := requiredMutation(ok, err, "pending prompt disappeared during binding"); err != nil {
			return false, err
		}
	}
	return len(requests) != 0, nil
}

var promptNewlines = strings.NewReplacer("\r\n", "\n", "\r", "\n")

func normalizedPassthroughPrompt(text string) string {
	return strings.TrimSpace(delivery.PaneInputText(promptNewlines.Replace(text)))
}

const (
	pasteOpens  = "<pasted_content id=\""
	pasteCloses = "</pasted_content id=\""
)

// withoutPasteMarks is a reported prompt as it was typed. Claude Code puts a
// pasted text between marks with an id, on lines of their own; seen in the
// input of its UserPromptSubmit hook, 2.1.358. Only a complete pair goes, so
// it is for the reported prompt alone and never for a text that was sent.
func withoutPasteMarks(prompt string) (string, bool) { return cutPasteMarks(prompt, "") }

// cutPasteMarks puts edge on both sides of each pasted text.
func cutPasteMarks(prompt, edge string) (string, bool) {
	rest, marked := promptNewlines.Replace(prompt), false
	var typed strings.Builder
	for {
		before, after, opens := strings.Cut(rest, pasteOpens)
		if !opens {
			typed.WriteString(rest)
			return typed.String(), marked
		}
		id, after, ended := strings.Cut(after, "\">\n")
		pasted, after, closes := strings.Cut(after, "\n"+pasteCloses+id+"\">")
		if !ended || !closes || id == "" || strings.ContainsAny(id, "\"<>\n") {
			typed.WriteString(before + pasteOpens)
			rest = rest[len(before)+len(pasteOpens):]
			continue
		}
		typed.WriteString(strings.TrimSuffix(before, "\n\n") + edge + pasted + edge)
		trimmed, between := strings.CutPrefix(after, "\n\n")
		if !between {
			trimmed = strings.TrimPrefix(after, "\n")
		}
		rest, marked = trimmed, true
	}
}

// An exact single delivery always wins. For agy, also try consuming
// complete prompts in delivery order. Never parse request markers out of
// user text or share a combined Chat final across different senders.
func matchingPassthroughPrompts(r records, driver core.DriverName, id core.IdentityID, prompt string, now uint64) ([]core.RequestID, error) {
	wanted := normalizedPassthroughPrompt(prompt)
	if wanted == "" {
		return nil, nil
	}
	rows, err := r.query(`SELECT p.request_id,COALESCE(p.prompt_text,a.message_text),p.records_reply,a.originator_identity_id
		FROM request_passthrough p JOIN request_attempts a ON a.request_id=p.request_id
		WHERE a.recipient_identity_id=? AND p.state='pending' AND p.delivered_at_ms>=?
		ORDER BY p.delivered_at_ms,p.request_id`, id, now-min(now, core.DeliveryBindWindowMs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	remaining := wanted
	var group []core.RequestID
	var sender core.IdentityID
	for rows.Next() {
		var request core.RequestID
		var text *string
		var recordsReply bool
		var from *core.IdentityID
		if err := rows.Scan(&request, &text, &recordsReply, &from); err != nil {
			return nil, err
		}
		if text == nil {
			continue
		}
		part := normalizedPassthroughPrompt(*text)
		if part == wanted {
			return []core.RequestID{request}, rows.Err()
		}
		if !driver.CombinesQueuedPrompts() || remaining == "" || part == "" {
			continue
		}
		if !recordsReply || from == nil || (len(group) > 0 && sender != *from) {
			continue
		}
		rest, ok := strings.CutPrefix(remaining, part)
		if !ok {
			continue
		}
		if rest != "" {
			rest, ok = strings.CutPrefix(rest, "\n")
			if !ok || rest == "" {
				continue
			}
		}
		sender = *from
		group = append(group, request)
		remaining = rest
	}
	if remaining != "" {
		return nil, rows.Err()
	}
	return group, rows.Err()
}

// handoverPendingFrom is native PENDING_FROM (storage/requests/turns.rs
// :7-13): the requests handed to identity ?1 that the turn starting at ?2
// accompanies, ?3 the floor of the bound window. The prompt's write and the
// read before it share it, so they cannot select differently.
const handoverPendingFrom = `FROM request_attempts a
		WHERE a.recipient_identity_id=?1 AND a.route_kind='inbox' AND a.request_kind='request'
			AND a.wake_state='sent' AND a.withdrawn_at_ms IS NULL AND a.prepared_at_ms BETWEEN ?3 AND ?2
			AND NOT EXISTS (SELECT 1 FROM request_responses f WHERE f.request_id=a.request_id)
			AND NOT EXISTS (SELECT 1 FROM request_passthrough p WHERE p.request_id=a.request_id)
			AND NOT EXISTS (SELECT 1 FROM request_turns t WHERE t.request_id=a.request_id)`

// handoverPending is native has_pending (turns.rs :23-35).
func handoverPending(r records, id core.IdentityID, now uint64) (bool, error) {
	var pending bool
	err := r.one("SELECT EXISTS(SELECT 1 "+handoverPendingFrom+")", id, now, now-min(now, core.DeliveryTurnWindowMs)).Scan(&pending)
	return pending, err
}

func openPromptRequestTurns(r records, id core.IdentityID, now uint64) (bool, error) {
	result, err := r.exec(`INSERT INTO request_turns(request_id,started_ms)
		SELECT a.request_id,?2 `+handoverPendingFrom,
		id, now, now-min(now, core.DeliveryTurnWindowMs))
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count > 0, err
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
	_, err := r.exec(`UPDATE capture_entries SET batch_id=?3,delivery='delivered',
			created_ms=CASE delivery WHEN 'pending' THEN ?2 ELSE created_ms END
		WHERE identity_id=?1 AND kind='input' AND source='incoming' AND request_id IN (`+selected+`)`, id, now, batch)
	return err
}

func reservePromptKeep(r records, owner core.IdentityID, batch string, now uint64) error {
	_, err := r.exec(`UPDATE capture_batches SET kept_owner_identity_id=?1
		WHERE id=?4 AND closed_ms IS NULL
			AND EXISTS (SELECT 1 FROM identities i JOIN identity_metadata m ON m.identity_id=i.id
				WHERE i.id=?1 AND i.retired_at_ms IS NULL AND m.key='user' AND m.value='true')
			AND NOT EXISTS (SELECT 1 FROM capture_entries e WHERE e.batch_id=?4 AND e.kind='input')
			AND `+keptReplyCountSQL+` < ?5`, owner, now, int64(now)-core.ResponseAcceptanceWindowMs, batch, keptReplyBudget)
	return err
}

func confirmDigestPromptInputs(r records, id core.IdentityID, batch, prompt string, now uint64) error {
	confirmed, err := scanRows(r, `UPDATE focus_checklists AS c SET confirmed_at_ms=?3
		WHERE c.identity_id=?1 AND c.projection='full' AND c.state='delivered'
			AND c.opportunity='idle' AND c.confirmed_at_ms IS NULL
			AND EXISTS (SELECT 1 FROM focus_items i LEFT JOIN request_passthrough p
				ON p.request_id=i.request_id AND p.state='bound' AND p.bound_at_ms=?3
				WHERE i.checklist_id=c.id AND (instr(?2,i.request_id)>0 OR p.request_id IS NOT NULL))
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
