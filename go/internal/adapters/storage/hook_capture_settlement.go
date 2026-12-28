package storage

import (
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const capturePinned = `(recent_responses.kept_owner_identity_id IS NOT NULL OR EXISTS (
		SELECT 1 FROM request_attempts a WHERE a.kept_capture_sequence=recent_responses.sequence
		AND a.keep_reply=1 AND a.keep_removed=0))`

// messageStillWaits is a message that nobody took yet, at ?now. It stays as
// long as its request: the seven days of an entry count from when it was
// taken, which is when delivery leaves pending and created_ms is set again.
func messageStillWaits(now string) string {
	return "(delivery='pending' AND kind='input' AND source='incoming' AND EXISTS(SELECT 1 FROM request_attempts a " +
		"WHERE a.request_id=capture_entries.request_id AND a.retention_expires_at_ms>" + now + "))"
}

// timelineTurnsPerWrite bounds the old turns that one write removes. Each costs
// two looks through the entries of every member, while no other process can
// write. A write adds at most one turn, so what is left soon goes too.
const timelineTurnsPerWrite = 8

// Native capture_batches.rs::prune records the highest missing sequence before
// removing expired links, then drops old batches only after their last link.
func pruneCaptureTimeline(r records, id core.IdentityID, now uint64) error {
	cutoff := now - min(now, responseTimelineRetentionMs)
	// Read the floor from the expiry index before preparing either write.
	// Old empty batches can still be due even when there are no old entries.
	var through int64
	err := r.one(`SELECT MAX(sequence) FROM capture_entries INDEXED BY capture_entries_expiry
		WHERE identity_id=?1 AND created_ms<=?2 AND NOT `+messageStillWaits("?3")+` GROUP BY identity_id`, id, cutoff, now).Scan(&through)
	if err != nil && !isNoRows(err) {
		return err
	}
	if err == nil {
		if _, err := r.exec(`INSERT INTO capture_floor(identity_id,through_sequence) VALUES(?,?)
			ON CONFLICT(identity_id) DO UPDATE SET through_sequence=MAX(through_sequence,excluded.through_sequence)`, id, through); err != nil {
			return err
		}
		if _, err := r.exec("DELETE FROM capture_entries WHERE identity_id=?1 AND created_ms<=?2 AND NOT "+messageStillWaits("?3"), id, cutoff, now); err != nil {
			return err
		}
	}
	_, err = r.exec(`DELETE FROM capture_batches WHERE id IN (SELECT id FROM capture_batches b WHERE identity_id=?1 AND created_ms<=?2
		AND NOT EXISTS(SELECT 1 FROM capture_entries WHERE batch_id=b.id) ORDER BY created_ms,id LIMIT ?3)`, id, cutoff, timelineTurnsPerWrite)
	return err
}

func pruneHookResponses(r records, id core.IdentityID, now uint64) error {
	var cutoff uint64
	err := r.one(`SELECT COALESCE((SELECT sequence FROM recent_responses WHERE identity_id=? AND ordinary_dropped=0
		ORDER BY sequence DESC LIMIT 1 OFFSET 1000),0)`, id).Scan(&cutoff)
	if err != nil {
		return err
	}
	const doomed = "identity_id=?1 AND ordinary_dropped=0 AND (expires_ms<=?2 OR sequence<=?3)"
	ops := []string{
		"INSERT INTO recent_response_floor(identity_id,dropped_through_ms) SELECT identity_id,MAX(ended_ms) FROM recent_responses WHERE " + doomed +
			" GROUP BY identity_id ON CONFLICT(identity_id) DO UPDATE SET dropped_through_ms=MAX(dropped_through_ms,excluded.dropped_through_ms)",
		"UPDATE recent_responses SET ordinary_dropped=1 WHERE " + doomed + " AND " + capturePinned,
		"DELETE FROM recent_responses WHERE ((ordinary_dropped=1 AND identity_id=?1) OR (" + doomed + ")) AND NOT " + capturePinned,
	}
	for _, op := range ops {
		if _, err := r.exec(op, id, now, cutoff); err != nil {
			return err
		}
	}
	return nil
}

func settleHookPassthrough(r records, c *core.HookPendingCapture, sequence, now uint64) error {
	const boundWindowMs = 21600000
	var floor uint64
	if c.NowMs > boundWindowMs {
		floor = c.NowMs - boundWindowMs
	}
	const ofAgent = "request_id IN (SELECT request_id FROM request_attempts WHERE recipient_identity_id=?1)"
	if _, err := r.exec("UPDATE request_passthrough SET state='no_answer',settled_at_ms=?3 WHERE state='bound' AND "+ofAgent+
		" AND (bound_session<>?2 OR bound_at_ms<?4)", c.Identity, c.Session, c.NowMs, floor); err != nil {
		return err
	}
	const inTurn = "state='bound' AND bound_session=?2 AND (?3 IS NULL OR bound_turn IS NULL OR bound_turn=?3) AND " + ofAgent
	if sequence == 0 {
		// An empty Codex Stop cannot answer a bound request. Keep its
		// exact turn eligible for a final until superseded or interrupted.
		if c.Provider == string(core.DriverCodex) && !c.Interrupted {
			_, err := r.exec("UPDATE request_passthrough SET state='no_answer',settled_at_ms=?4 WHERE records_reply=0 AND "+inTurn, c.Identity, c.Session, c.Turn, c.NowMs)
			return err
		}
		_, err := r.exec("UPDATE request_passthrough SET state='no_answer',settled_at_ms=?4 WHERE "+inTurn, c.Identity, c.Session, c.Turn, c.NowMs)
		return err
	}
	type boundRequest struct {
		id           core.RequestID
		sender       *core.IdentityID
		recordsReply bool
	}
	answered, err := scanRows(r, `SELECT p.request_id,a.originator_identity_id,p.records_reply FROM request_passthrough p
		JOIN request_attempts a ON a.request_id=p.request_id WHERE p.state='bound' AND p.bound_session=?2
		AND (?3 IS NULL OR p.bound_turn IS NULL OR p.bound_turn=?3) AND a.recipient_identity_id=?1`,
		func(row scanner) (boundRequest, error) {
			var b boundRequest
			err := row.Scan(&b.id, &b.sender, &b.recordsReply)
			return b, err
		}, c.Identity, c.Session, c.Turn)
	if err != nil {
		return err
	}
	for _, request := range answered {
		if request.recordsReply {
			if err := settleCapturedReply(r, request.id, c.Response.Text, c.NowMs); err != nil {
				return err
			}
		}
	}
	if len(answered) == 1 {
		if err := pinHookPassthrough(r, answered[0].id, sequence, now); err != nil {
			return err
		}
	}
	text := c.Response.Text
	if len(text) > 8192 {
		end := 8192
		for !utf8.RuneStart(text[end]) {
			end--
		}
		text = text[:end]
	}
	_, err = r.exec(`UPDATE request_passthrough SET state='answered',answer_text=?4,answer_truncated=?5,
		answer_provider=?6,answer_ended_ms=?7,settled_at_ms=?7,answer_response=?8 WHERE `+inTurn,
		c.Identity, c.Session, c.Turn, text, c.Response.OriginalBytes > uint64(len(text)), c.Provider, c.NowMs, sequence)
	if err != nil {
		return err
	}
	for _, request := range answered {
		if request.sender != nil && !request.recordsReply {
			if err := raiseAttention(r, request.id, *request.sender, false); err != nil {
				return err
			}
		}
	}
	_, err = r.exec(`INSERT INTO capture_acknowledgements(entry_sequence,request_id,identity_id,revision)
		SELECT e.sequence,a.request_id,a.originator_identity_id,a.attention_revision
		FROM request_passthrough p JOIN request_attempts a ON p.request_id=a.request_id
		JOIN capture_entries e ON e.identity_id=a.recipient_identity_id AND e.response_sequence=p.answer_response AND e.kind='final'
		WHERE p.answer_response=? AND p.records_reply=0 AND a.originator_identity_id IS NOT NULL AND a.response_submitted_at_ms IS NULL
		ON CONFLICT DO NOTHING`, sequence)
	return err
}

// settleCapturedReply gives the first final the same retention, flow and
// attention as an explicit reply. A failed final must not undo the capture.
func settleCapturedReply(r records, id core.RequestID, body string, now uint64) error {
	if _, err := r.exec("SAVEPOINT captured_reply"); err != nil {
		return err
	}
	refusal, err := recordCapturedFinal(r, id, body, now)
	if err != nil {
		refusal = "error"
	}
	if refusal != "" {
		if _, err := r.exec("ROLLBACK TO captured_reply"); err != nil {
			return err
		}
	}
	if _, err := r.exec("RELEASE captured_reply"); err != nil {
		return err
	}
	if refusal == "" {
		return nil
	}
	_, err = r.exec("UPDATE request_passthrough SET reply_refusal=?2 WHERE request_id=?1 AND records_reply=1", id, refusal)
	return err
}

func recordCapturedFinal(r records, id core.RequestID, body string, now uint64) (string, error) {
	existing, err := r.Responses().FindByRequest(id)
	if err != nil || existing != nil {
		return "", err
	}
	attempt, err := r.Requests().FindByID(id)
	if err != nil {
		return "", err
	}
	if attempt == nil {
		return "closed", nil
	}
	if !core.ValidExchangeText(body) {
		return "too_large", nil
	}
	refusal, err := answerRefusal(r, *attempt, now)
	if err != nil {
		return "", err
	}
	if refusal != nil {
		return "closed", nil
	}
	_, err = storeFinal(r, *attempt, body, now)
	return "", err
}

func pinHookPassthrough(r records, id core.RequestID, sequence, now uint64) error {
	acceptanceFloor := int64(now) - int64(core.ResponseAcceptanceWindowMs)
	_, err := r.exec(`UPDATE request_attempts SET kept_capture_sequence=?2
		WHERE request_id=?1 AND keep_reply=1 AND keep_removed=0
		  AND kept_capture_sequence IS NULL AND withdrawn_at_ms IS NULL
		  AND (expires_at_ms>?3 OR prepared_at_ms>?4)
		  AND EXISTS (SELECT 1 FROM capture_entries e
			JOIN capture_entries input ON input.batch_id=e.batch_id
			JOIN request_passthrough p ON p.request_id=input.request_id
			WHERE e.response_sequence=?2 AND e.kind='final' AND input.kind='input'
			  AND input.source='incoming' AND input.request_id=request_attempts.request_id AND p.folded=0)`, id, sequence, now, acceptanceFloor)
	return err
}
