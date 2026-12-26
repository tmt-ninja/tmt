package storage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.CaptureStore = (*Storage)(nil)

const nativeCaptureBindingColumns = `b.id,b.identity_id,b.pane_id,b.server_id,b.socket_path,
	b.server_pid,b.server_start_time,b.pane_pid,b.runtime_state,b.last_transition,
	b.runtime_pid,b.runtime_start_identity,b.observed_provider_session_id,b.launch_owner_pid,
	b.launch_owner_start_identity,b.transport,b.pane_incarnation,b.runtime_start_refusal,b.plain_program`

func readHookReceipt(r records, id core.HookEventID) (*core.HookCaptureReceipt, error) {
	receipt := core.HookCaptureReceipt{EventID: id}
	err := r.one("SELECT identity_id,batch_id,outcome,committed_ms FROM hook_capture_receipts WHERE event_id=?", id).
		Scan(&receipt.IdentityID, &receipt.BatchID, &receipt.Outcome, &receipt.CommittedAtMs)
	return optional(&receipt, err)
}

func writeHookReceipt(r records, receipt core.HookCaptureReceipt) error {
	_, err := r.exec("INSERT INTO hook_capture_receipts(event_id,identity_id,batch_id,outcome,committed_ms) VALUES(?,?,?,?,?)",
		receipt.EventID, receipt.IdentityID, receipt.BatchID, receipt.Outcome, receipt.CommittedAtMs)
	return err
}

// MayHaveEndedTurn reads the receipt that every captured turn end leaves in the
// transaction that records the agent idle.
func (r bindingRows) MayHaveEndedTurn(id core.IdentityID, sinceMs, nowMs uint64) (bool, error) {
	if nowMs >= sinceMs+hookRetentionMs {
		return true, nil // Its receipt may have been pruned.
	}
	var ended bool
	err := r.one("SELECT EXISTS(SELECT 1 FROM hook_capture_receipts WHERE committed_ms>=? AND identity_id=?)", sinceMs, id).Scan(&ended)
	return ended, err
}

// RecordUnpublishedCapture matches native CapturePublication::record_failure.
// A receipt consumes the failed event even if its failure entry cannot be
// attributed. An existing receipt wins inside the same writer.
func (s *Storage) RecordUnpublishedCapture(ctx context.Context, event core.HookCaptureEvent, publication core.HookPublication, cause error) error {
	if publication.Status != core.HookPublicationUnpublished || cause == nil || errors.Is(cause, ErrHookQueueUnavailable) {
		return nil
	}
	if !event.Valid() {
		return errors.New("invalid unpublished hook capture event")
	}
	if event.Capture == nil || event.Capture.Interrupted || event.Capture.Response == nil {
		return nil
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		return errors.New("unpublished hook capture requires a deadline")
	}
	capture := *event.Capture
	if capture.Provisional {
		capture.Batch = nil // Native recorded_batch excludes provisional IDs.
	}
	reason := "storage_error"
	if IsBusy(cause) {
		reason = "budget_timeout"
	}
	return s.transact(ctx, false, func(r records) error {
		if !time.Now().Before(deadline) {
			return context.DeadlineExceeded
		}
		existing, err := readHookReceipt(r, event.ID)
		if err != nil || existing != nil {
			return err
		}
		attributable, err := unpublishedCaptureAttributable(r, &capture, uint64(time.Now().UnixMilli()))
		if err != nil {
			return err
		}
		if attributable {
			if _, err := r.exec("INSERT INTO capture_entries(identity_id,batch_id,kind,failure,created_ms) VALUES(?,?,'failure',?,?)",
				capture.Identity, capture.Batch, reason, capture.NowMs); err != nil {
				return err
			}
		}
		return writeHookReceipt(r, core.HookCaptureReceipt{
			EventID: event.ID, IdentityID: &capture.Identity, BatchID: capture.Batch,
			Outcome: core.HookCaptureNotApplicable, CommittedAtMs: uint64(time.Now().UnixMilli()),
		})
	})
}

// Native finish_capture_disposition accepts a historically recorded batch
// with exact coordinates. An unbatched failure needs current runtime authority.
func unpublishedCaptureAttributable(r records, capture *core.HookPendingCapture, now uint64) (bool, error) {
	var attributable bool
	if capture.Batch != nil {
		err := r.one(`SELECT EXISTS(SELECT 1 FROM capture_batches b
			JOIN identities i ON i.id=b.identity_id AND i.retired_at_ms IS NULL
			JOIN bindings live ON live.identity_id=i.id AND live.id=b.binding_id
			WHERE b.id=? AND b.identity_id=? AND b.binding_id=? AND b.driver=? AND b.session_id=?
				AND b.runtime_pid=? AND b.runtime_start=?)`, capture.Batch, capture.Identity, capture.Binding,
			capture.Provider, capture.Session, capture.PID, capture.Start).Scan(&attributable)
		if err != nil || !attributable {
			return false, err
		}
		duplicate, err := sameHookFinal(r, capture, now)
		return !duplicate && err == nil, err
	}
	err := r.one(`SELECT EXISTS(SELECT 1 FROM bindings b
		JOIN identities i ON i.id=b.identity_id AND i.retired_at_ms IS NULL
		JOIN identity_session_preferences p ON p.identity_id=b.identity_id
		WHERE b.identity_id=? AND b.id=? AND b.runtime_state='running' AND b.runtime_pid=?
			AND b.runtime_start_identity=? AND b.observed_provider_session_id=?
			AND p.remembered_harness=? AND p.provider_session_id=?)`, capture.Identity, capture.Binding, capture.PID,
		capture.Start, capture.Session, capture.Provider, capture.Session).Scan(&attributable)
	return attributable, err
}

func (s *Storage) CommitCapture(ctx context.Context, event core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
	return commitCapture(ctx, event, s.transact)
}

// CommitIndependentDirectCapture is native capture_turn_end for the
// definitely unavailable queue path. The receipt names the batch observed
// at preparation, even when this writer has to create a batch for the final.
func (s *Storage) CommitIndependentDirectCapture(ctx context.Context, event core.HookCaptureEvent,
	p ports.HookCapturePreparation,
) (core.HookCaptureReceipt, error) {
	c := event.Capture
	if !event.Valid() || c == nil || p.Driver != core.DriverClaude && p.Driver != core.DriverCodex || c.Provider != string(p.Driver) ||
		!independentHookHost(&p.Expected) || p.Owner != (core.ProcessIncarnation{}) || p.Expected.Session.LaunchOwner != nil ||
		c.Identity != p.Expected.IdentityID || c.Binding != p.Expected.ID || c.Session != p.ProviderSession ||
		c.PID != p.Runtime.PID || c.Start != p.Runtime.StartIdentity || c.NowMs != p.ObservedAtMs || !equalOptionalText(c.Turn, p.Turn) ||
		// A usage-only Stop has no direct capture: native skips it when
		// there is no activity (provider_hook_command.rs:586-592).
		p.UsageOnly {
		return core.HookCaptureReceipt{}, errors.New("invalid independent direct capture")
	}
	var receipt core.HookCaptureReceipt
	err := s.transact(ctx, false, func(r records) error {
		existing, err := readHookReceipt(r, event.ID)
		if err != nil {
			return err
		}
		if existing != nil {
			receipt = *existing
			return nil
		}
		recorded := *c
		if recorded.Provisional {
			recorded.Batch, recorded.Provisional = nil, false
		}
		now := uint64(time.Now().UnixMilli())
		// Native adopts a new direct batch after commit for the usage
		// follow-up. Keep that wake open until its sample can close it.
		usage := event.FollowUp.Usage && (recorded.Batch != nil || c.Provisional && c.Admitted == core.HookCaptureCommitted)
		outcome, err := commitIndependentDirect(r, recorded, p, usage, now)
		if err != nil {
			return err
		}
		receipt = core.HookCaptureReceipt{EventID: event.ID, IdentityID: &recorded.Identity, BatchID: recorded.Batch,
			Outcome: outcome, CommittedAtMs: now}
		return writeHookReceipt(r, receipt)
	})
	return receipt, err
}

func commitIndependentDirect(r records, recorded core.HookPendingCapture, p ports.HookCapturePreparation,
	usage bool, now uint64,
) (core.HookCaptureOutcome, error) {
	fresh, err := readCapturePreparation(r, p, true)
	if err != nil {
		return "", err
	}
	if fresh == nil || !equalOptionalText(recorded.Batch, fresh.Batch) {
		recorded.Admitted = core.HookCaptureNotApplicable
		if recorded.Response == nil {
			return recorded.Admitted, nil
		}
		attributable, err := unpublishedCaptureAttributable(r, &recorded, now)
		if err != nil || !attributable {
			return recorded.Admitted, err
		}
		return recorded.Admitted, recordHookFailure(r, &recorded, true, false)
	}
	// Only the admission is recomputed. The provider payload is the exact
	// text, model and transition the original event prepared.
	recorded.Admitted = fresh.Admitted
	duplicate, err := sameHookFinal(r, &recorded, now)
	if err != nil {
		return "", err
	}
	if recorded.Admitted != core.HookCaptureCommitted {
		return recorded.Admitted, recordHookFailure(r, &recorded, true, duplicate)
	}
	if duplicate {
		return core.HookCaptureDuplicate, nil
	}
	if recorded.Batch == nil {
		id, err := beginPromptBatch(r, promptBoundary{binding: p.Expected, driver: p.Driver, runtime: p.Runtime,
			session: recorded.Session, turn: recorded.Turn, now: recorded.NowMs})
		if err != nil {
			return "", err
		}
		recorded.Batch = &id
	}
	return appendAdmittedHookFinal(r, &recorded, usage, true, now)
}

// CommitCaptureWithin uses the Digest worker's remaining budget for Core
// contention, then restores the opened connection's busy timeout. The caller
// supplies a deadline that already excludes the completion reserve.
func (s *Storage) CommitCaptureWithin(ctx context.Context, event core.HookCaptureEvent) (_ core.HookCaptureReceipt, err error) {
	deadline, ok := ctx.Deadline()
	if !ok {
		return core.HookCaptureReceipt{}, errors.New("bounded hook capture requires a deadline")
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return core.HookCaptureReceipt{}, err
	}
	defer conn.Close()
	previous, err := connectionBusyTimeout(ctx, conn)
	if err != nil {
		return core.HookCaptureReceipt{}, err
	}
	defer restoreBusyTimeout(ctx, conn, previous, &err)
	return commitCapture(ctx, event, func(ctx context.Context, readOnly bool, fn func(records) error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := setBusyTimeout(ctx, conn, time.Until(deadline)); err != nil {
			return err
		}
		return transactOn(ctx, s.beginOn(conn), readOnly, fn)
	})
}

func commitCapture(ctx context.Context, event core.HookCaptureEvent, transact func(context.Context, bool, func(records) error) error) (core.HookCaptureReceipt, error) {
	if !event.Valid() {
		return core.HookCaptureReceipt{}, errors.New("invalid hook capture event")
	}
	var receipt *core.HookCaptureReceipt
	err := transact(ctx, true, func(r records) error {
		var err error
		receipt, err = readHookReceipt(r, event.ID)
		return err
	})
	if err == nil && receipt == nil {
		err = transact(ctx, false, func(r records) error {
			var err error
			receipt, err = readHookReceipt(r, event.ID)
			if err != nil || receipt != nil {
				return err
			}
			next := core.HookCaptureReceipt{EventID: event.ID, IdentityID: event.Identity(),
				Outcome: core.HookCaptureNotApplicable, CommittedAtMs: uint64(time.Now().UnixMilli())}
			if c := event.Capture; c != nil {
				next.BatchID = c.Batch
				next.Outcome, err = commitHookFinal(r, c, event.FollowUp.Usage, next.CommittedAtMs)
				if err != nil {
					return err
				}
			}
			err = writeHookReceipt(r, next)
			receipt = &next
			return err
		})
	}
	if err != nil {
		return core.HookCaptureReceipt{}, err
	}
	return *receipt, nil
}

func commitHookFinal(r records, c *core.HookPendingCapture, usage bool, now uint64) (core.HookCaptureOutcome, error) {
	identity, err := r.Identities().FindByID(c.Identity)
	if err != nil {
		return "", err
	}
	if identity == nil {
		return core.HookCaptureRetiredIdentity, nil
	}
	if usageOnlyCapture(c, usage) {
		// Native usage_only keeps a real batch and tests it by id and
		// identity only (hook_queue/capture.rs:235-246, :447, :956-979): the
		// turnless Stop captures nothing and changes nothing here, and the
		// usage read decides the sample from the receipt.
		if c.Batch == nil {
			return core.HookCaptureNotApplicable, nil
		}
		var exists bool
		if err := r.one("SELECT EXISTS(SELECT 1 FROM capture_batches WHERE id=? AND identity_id=?)", c.Batch, c.Identity).Scan(&exists); err != nil {
			return "", err
		}
		if !exists {
			return core.HookCaptureMissingBatch, nil
		}
		return core.HookCaptureNotApplicable, nil
	}

	currentBatch, err := openCaptureBatch(r, c)
	if err != nil {
		return "", err
	}
	current, err := currentCapture(r, c, currentBatch)
	if err != nil {
		return "", err
	}

	if c.Batch == nil && c.Admitted != core.HookCaptureCommitted {
		return c.Admitted, recordHookFailure(r, c, current, false)
	}

	// A recorded batch is historical authority only for its own binding and process.
	var batchExists bool
	err = r.one(`SELECT EXISTS(SELECT 1 FROM capture_batches WHERE id=? AND identity_id=? AND binding_id=?
		AND driver=? AND session_id=? AND runtime_pid=? AND runtime_start=? AND provider_turn IS ?)`,
		c.Batch, c.Identity, c.Binding, c.Provider, c.Session, c.PID, c.Start, c.Turn).Scan(&batchExists)
	if err != nil {
		return "", err
	}
	if batchExists && c.Provider == string(core.DriverCodex) {
		matches, err := codexPromptSelectionMatches(r, c.Binding, core.ProcessIncarnation{PID: c.PID, StartIdentity: c.Start}, c.Session, c.Batch)
		if err != nil || !matches {
			return core.HookCaptureNotApplicable, err
		}
	}
	if !batchExists {
		if c.Provisional && c.Provider == string(core.DriverCodex) {
			expected, err := codexBatchID(r, c.Binding, core.ProcessIncarnation{PID: c.PID, StartIdentity: c.Start}, c.Session, c.Turn, c.NowMs)
			if err != nil || c.Batch == nil || expected != *c.Batch {
				return core.HookCaptureNotApplicable, err
			}
		}
		if !c.Provisional {
			// Native associates a refused stale-turn diagnostic with the
			// currently recorded batch, even when its turn differs. This
			// grants no authority to retain a final.
			if current && c.Provider == string(core.DriverCodex) && c.Admitted == core.HookCaptureNoAdmittedStart {
				var independent bool
				err := r.one(`SELECT EXISTS(SELECT 1 FROM bindings
					WHERE identity_id=? AND id=? AND transport='tmux' AND launch_owner_pid IS NULL)`,
					c.Identity, c.Binding).Scan(&independent)
				if err != nil {
					return "", err
				}
				if independent {
					attributable, err := unpublishedCaptureAttributable(r, c, now)
					if err != nil || !attributable {
						return c.Admitted, err
					}
					return c.Admitted, recordHookFailure(r, c, true, false)
				}
			}
			return core.HookCaptureMissingBatch, nil
		}
		var closed *uint64
		if !current {
			closed = &c.NowMs
		}
		_, err = r.exec(`INSERT INTO capture_batches(id,identity_id,binding_id,driver,session_id,runtime_pid,runtime_start,provider_turn,created_ms,closed_ms)
			VALUES(?,?,?,?,?,?,?,?,?,?)`, c.Batch, c.Identity, c.Binding, c.Provider, c.Session, c.PID, c.Start, c.Turn, c.NowMs, closed)
		if err != nil {
			return "", err
		}
	}
	duplicate, err := sameHookFinal(r, c, now)
	if err != nil {
		return "", err
	}
	if c.Admitted != core.HookCaptureCommitted {
		return c.Admitted, recordHookFailure(r, c, current, duplicate)
	}
	if duplicate && !c.Continuation {
		return core.HookCaptureDuplicate, nil
	}
	return appendAdmittedHookFinal(r, c, usage, current, now)
}

func appendAdmittedHookFinal(r records, c *core.HookPendingCapture, usage, current bool, now uint64) (core.HookCaptureOutcome, error) {
	var sequence uint64
	var err error
	if c.Response != nil && !c.Interrupted {
		// Agy has no provider turn id. Its remembered batch can remain open
		// after Stop. Fence both queued and direct commits here, including two
		// prepared before either committed. An activity-only Stop has no final.
		if c.Provider == string(agyDriver) && !c.Continuation {
			var answered bool
			if err := r.one("SELECT EXISTS(SELECT 1 FROM capture_entries WHERE batch_id=? AND kind='final')", c.Batch).Scan(&answered); err != nil {
				return "", err
			}
			if answered {
				return core.HookCaptureNoAdmittedStart, nil
			}
		}
		sequence, err = appendHookFinal(r, c)
		if err != nil {
			return "", err
		}
	}
	if current {
		if err := settleCurrentCapture(r, c, usage, sequence, now); err != nil {
			return "", err
		}
	}
	return core.HookCaptureCommitted, nil
}

// usageOnlyCapture is the prepared shape of a Codex Stop that named no turn
// (HookCapturePreparation.UsageOnly): no turn, no admission, no response,
// only its usage follow-up.
func usageOnlyCapture(c *core.HookPendingCapture, usage bool) bool {
	return usage && c.Provider == string(core.DriverCodex) && c.Turn == nil && c.Response == nil && !c.Interrupted &&
		!c.Provisional && c.Admitted == core.HookCaptureNotApplicable
}

// Pi capture selects the batch of the exact remembered runtime and session,
// matching native capture_batches::current.
func openCaptureBatch(r records, c *core.HookPendingCapture) (*string, error) {
	var id string
	var err error
	if c.Provider == string(piDriver) {
		err = r.one(`SELECT b.id FROM capture_batches b JOIN identity_session_preferences p ON p.identity_id=b.identity_id
			WHERE b.identity_id=? AND b.binding_id=? AND b.driver='pi' AND b.session_id=? AND b.runtime_pid=?
				AND b.runtime_start=? AND b.provider_turn IS NULL AND b.closed_ms IS NULL
				AND p.remembered_harness='pi' AND p.runtime_mode='default' AND p.provider_session_id=b.session_id`,
			c.Identity, c.Binding, c.Session, c.PID, c.Start).Scan(&id)
	} else if c.Provider == string(agyDriver) {
		return currentRememberedCaptureBatch(r, c.Identity)
	} else {
		err = r.one("SELECT id FROM capture_batches WHERE identity_id=? AND closed_ms IS NULL", c.Identity).Scan(&id)
	}
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

// Native capture_batches::current selects the batch of the remembered key.
func currentRememberedCaptureBatch(r records, identity core.IdentityID) (*string, error) {
	var id string
	err := r.one(`SELECT b.id FROM capture_batches b
		JOIN identity_session_preferences p ON p.identity_id=b.identity_id
		JOIN bindings live ON live.identity_id=b.identity_id
		WHERE b.identity_id=? AND b.closed_ms IS NULL AND b.binding_id=live.id
		  AND b.driver=p.remembered_harness AND b.session_id=p.provider_session_id
		  AND b.runtime_pid=live.runtime_pid AND b.runtime_start=live.runtime_start_identity`, identity).Scan(&id)
	if isNoRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func currentCapture(r records, c *core.HookPendingCapture, batch *string) (bool, error) {
	if !equalOptionalText(batch, c.Batch) && !(c.Provisional && batch == nil) {
		return false, nil
	}
	b, err := r.Bindings().FindByIdentity(c.Identity)
	if err != nil || b == nil {
		return false, err
	}
	s := b.Session
	if b.ID != c.Binding || s.RuntimeState != "running" || s.Runtime == nil || s.Runtime.PID != c.PID ||
		s.Runtime.StartIdentity != c.Start || s.ProviderSessionID == nil || *s.ProviderSessionID != c.Session {
		return false, nil
	}
	fingerprint, err := captureBindingFingerprint(r, c.Identity)
	return fingerprint == c.BindingFingerprint, err
}

func captureBindingFingerprint(r records, identity core.IdentityID) (string, error) {
	var encoded string
	if err := r.one("SELECT json_array("+nativeCaptureBindingColumns+") FROM bindings b WHERE b.identity_id=?", identity).Scan(&encoded); err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(encoded))
	return hex.EncodeToString(digest[:]), nil
}

func equalOptionalText(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func sameHookFinal(r records, c *core.HookPendingCapture, now uint64) (bool, error) {
	// A missed prompt boundary can leave two distinct finals on one
	// Codex turn. Stop and the runner share the same UTF-8 limit, so
	// compare the retained text even when the original lengths differ.
	if c.Provider == string(core.DriverCodex) && c.Batch != nil && c.Turn != nil && c.Response != nil && !c.Continuation {
		var found bool
		err := r.one(`SELECT EXISTS(SELECT 1 FROM capture_batches b
   JOIN capture_entries e ON e.batch_id=b.id
   JOIN recent_responses f ON f.sequence=e.response_sequence
   WHERE b.id=? AND b.session_id=? AND b.provider_turn=? AND e.kind='final' AND f.text=?)`,
			c.Batch, c.Session, c.Turn, c.Response.Text).Scan(&found)
		return found, err
	}
	if c.Batch == nil || c.Response == nil || c.Response.OriginalBytes != uint64(len(c.Response.Text)) {
		return false, nil
	}
	var found bool
	err := r.one(`SELECT EXISTS(SELECT 1 FROM capture_entries e JOIN recent_responses f ON f.sequence=e.response_sequence
		WHERE e.batch_id=? AND e.kind='final' AND f.ordinary_dropped=0 AND f.truncated=0
		  AND f.text=? AND f.original_bytes=? AND f.expires_ms>?)`, c.Batch, c.Response.Text, c.Response.OriginalBytes, now).Scan(&found)
	return found, err
}

func recordHookFailure(r records, c *core.HookPendingCapture, current, duplicate bool) error {
	if (c.Admitted != core.HookCaptureNotApplicable && c.Admitted != core.HookCaptureNoAdmittedStart) ||
		c.Interrupted || c.Response == nil || duplicate {
		return nil
	}
	if c.Batch == nil && !current {
		return nil
	}
	if c.Batch != nil {
		var attributable bool
		if err := r.one("SELECT EXISTS(SELECT 1 FROM bindings WHERE identity_id=? AND id=?)", c.Identity, c.Binding).Scan(&attributable); err != nil || !attributable {
			return err
		}
	}
	_, err := r.exec("INSERT INTO capture_entries(identity_id,batch_id,kind,failure,created_ms) VALUES(?,?,'failure','worker_error',?)",
		c.Identity, c.Batch, c.NowMs)
	return err
}

func appendHookFinal(r records, c *core.HookPendingCapture) (uint64, error) {
	expires, ok := core.CheckedDeadline(c.NowMs, responseTimelineRetentionMs)
	if !ok {
		return 0, errors.New("invalid final retention time")
	}
	response := c.Response
	var sequence uint64
	err := r.one(`INSERT INTO recent_responses(identity_id,text,ended_ms,provider,truncated,session_id,expires_ms,original_bytes,kept_owner_identity_id)
		VALUES(?,?,?,?,?,?,?,?,(SELECT kept_owner_identity_id FROM capture_batches WHERE id=? AND closed_ms IS NULL)) RETURNING sequence`,
		c.Identity, response.Text, c.NowMs, c.Provider, response.OriginalBytes > uint64(len(response.Text)), c.Session, expires, response.OriginalBytes, c.Batch).Scan(&sequence)
	if err != nil {
		return 0, err
	}
	if _, err := r.exec("INSERT INTO capture_entries(identity_id,batch_id,kind,response_sequence,created_ms) VALUES(?,?,'final',?,?)",
		c.Identity, c.Batch, sequence, c.NowMs); err != nil {
		return 0, err
	}
	if err := pruneCaptureTimeline(r, c.Identity, c.NowMs); err != nil {
		return 0, err
	}
	_, err = r.exec("UPDATE capture_batches SET kept_owner_identity_id=NULL WHERE id=? AND closed_ms IS NULL AND kept_owner_identity_id IS NOT NULL", c.Batch)
	if err != nil {
		return 0, err
	}
	return sequence, pruneHookResponses(r, c.Identity, c.NowMs)
}

func settleCurrentCapture(r records, c *core.HookPendingCapture, usage bool, sequence, now uint64) error {
	// Native hook_queue/capture.rs settles the exact current turn even when
	// its activity is already idle and needs no rewrite.
	if err := recordCaptureIdle(r, c); err != nil {
		return err
	}
	if c.Continuation {
		if err := endDigestContinuation(r, c.Identity, c.NowMs); err != nil {
			return err
		}
	}
	if _, err := r.exec(`UPDATE request_turns SET ended_ms=MAX(?2,started_ms) WHERE ended_ms IS NULL
		AND request_id IN (SELECT request_id FROM request_attempts WHERE recipient_identity_id=?1)`, c.Identity, c.NowMs); err != nil {
		return err
	}
	if err := settleHookPassthrough(r, c, sequence, now); err != nil {
		return err
	}
	if !usage || c.Interrupted {
		if err := closeWakeTurn(r, c.Identity, c.NowMs, nil); err != nil {
			return err
		}
	}
	if c.Response == nil || c.Interrupted {
		if _, err := r.exec("UPDATE capture_batches SET kept_owner_identity_id=NULL WHERE id=? AND kept_owner_identity_id IS NOT NULL", c.Batch); err != nil {
			return err
		}
	}
	if c.Interrupted {
		_, err := r.exec("UPDATE capture_batches SET closed_ms=MAX(created_ms,?) WHERE id=? AND closed_ms IS NULL", c.NowMs, c.Batch)
		return err
	}
	return nil
}

func recordCaptureIdle(r records, c *core.HookPendingCapture) error {
	var state *string
	var version *uint16
	err := r.one(`SELECT driver_state,driver_state_version FROM identity_session_preferences
		WHERE identity_id=?1 AND remembered_harness=?2 AND provider_session_id=?3
			AND (?2<>'pi' OR runtime_mode='default')`, c.Identity, c.Provider, c.Session).Scan(&state, &version)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (state == nil || version == nil) {
		return nil
	}
	if err != nil {
		return err
	}
	if (c.Provider == string(piDriver) || c.Provider == string(agyDriver)) &&
		readDriverState(&core.ResumeDriverState{Version: *version, JSON: *state}) == nil {
		return nil
	}
	var document map[string]json.RawMessage
	if err := json.Unmarshal([]byte(*state), &document); err != nil {
		return err
	}
	if len(document["activity"]) == 0 {
		return nil
	}
	var activity launchActivity
	if err := json.Unmarshal(document["activity"], &activity); err != nil {
		return err
	}
	if !safeTime(c.NowMs) || activity.PID != c.PID || activity.Start != c.Start || activity.Session != c.Session ||
		!equalOptionalText(activity.Turn, c.Turn) || c.NowMs < activity.LastActivityMs ||
		(activity.State == "idle" && (!c.Continuation || c.NowMs <= activity.LastActivityMs)) {
		return nil
	}
	var owner *core.ProcessIncarnation
	var fence string
	if c.Provider == string(core.DriverCodex) {
		owner, fence, err = codexCaptureFence(r, c)
		if err != nil {
			return err
		}
	}
	activity.State, activity.SinceMs, activity.LastActivityMs = "idle", c.NowMs, c.NowMs
	if c.Model != nil && concreteRuntimeModel(core.DriverName(c.Provider), *c.Model) {
		if err := recordHookModel(document, *c.Model, c.NowMs); err != nil {
			return err
		}
	}
	var encoded string
	var next uint16
	if c.Provider == string(piDriver) || c.Provider == string(agyDriver) {
		encoded, next, err = runtimeActivityDocument(document, &activity)
	} else {
		encoded, next, err = activityDocument(document, activity)
	}
	if err != nil {
		return err
	}
	_, err = r.exec("UPDATE identity_session_preferences SET driver_state=?,driver_state_version=? WHERE identity_id=?", encoded, next, c.Identity)
	if err != nil || owner == nil {
		return err
	}
	return refreshCodexActivityFence(r, c.Binding, *owner, fence)
}

func recordHookModel(document map[string]json.RawMessage, model string, now uint64) error {
	if !validHookModel(model) {
		return nil
	}
	value, err := output.Marshal(struct {
		Model        string `json:"model"`
		ObservedAtMs uint64 `json:"observedAtMs"`
	}{model, now})
	if err == nil {
		document["observed"] = value
	}
	return err
}

func validHookModel(model string) bool {
	if model == "" || len(model) > 128 || model[0] == '-' {
		return false
	}
	for _, ch := range model {
		if !(ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch >= '0' && ch <= '9' || strings.ContainsRune("-._:/[]@", ch)) {
			return false
		}
	}
	return true
}
