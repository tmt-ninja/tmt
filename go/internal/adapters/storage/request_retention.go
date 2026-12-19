package storage

import (
	"context"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/jobcalendar"
)

const (
	cleanupBatchSize = 100
	reclaimPageLimit = 64
)

// Native request/service.rs::read runs housekeeping in the same writer as
// admitted attention operations. Incoming polling uses observation instead.
func (s *RequestService) transactAttention(ctx context.Context, observe bool, fn func(records, uint64) error) error {
	if observe {
		return s.transact(ctx, true, fn)
	}
	var retainedAt uint64
	err := s.transact(ctx, false, func(r records, now uint64) error {
		if err := pruneRequests(r, now); err != nil {
			return err
		}
		retainedAt = now
		return fn(r, now)
	})
	if err == nil {
		_ = s.store.pruneHookReceipts(ctx, retainedAt)
	}
	return err
}

// Read paths interpret deadlines in their snapshot. Bounded physical cleanup
// runs when a request writer is already held, so a result read stays deferred.
func pruneRequests(r records, now uint64) error {
	if err := expireAttempts(r, now); err != nil {
		return err
	}
	const flowHorizon = core.ExchangeFlowMaxWindowMs + core.ExchangeFlowBucketMs
	flowCutoff := now - min(now, flowHorizon)
	settledCutoff := now - min(now, core.MetadataSettlementFloorMs)
	// Preparing an empty UPDATE or DELETE still compiles its triggers and
	// foreign-key actions. Probe each deadline index in this writer first.
	// These are necessary conditions only: the mutations below still own
	// eligibility, pinning, ordering and the per-table batch limits.
	var flow, prompts, responses, attempts, checklists bool
	if err := r.one(`SELECT
		EXISTS(SELECT 1 FROM exchange_flow WHERE bucket_start_ms <= ?1),
		EXISTS(SELECT 1 FROM request_attempts WHERE message_text IS NOT NULL AND message_expires_at_ms <= ?2),
		EXISTS(SELECT 1 FROM request_responses WHERE response_expires_at_ms <= ?2),
		EXISTS(SELECT 1 FROM request_attempts WHERE retention_expires_at_ms <= ?2),
		EXISTS(SELECT 1 FROM focus_checklists WHERE state IN ('delivered', 'definitely_unsent') AND created_at_ms <= ?3)`,
		flowCutoff, now, settledCutoff).Scan(&flow, &prompts, &responses, &attempts, &checklists); err != nil {
		return err
	}
	statements := [...]struct {
		due   bool
		query string
		args  []any
	}{
		{flow && now >= flowHorizon, `DELETE FROM exchange_flow WHERE rowid IN (
			SELECT rowid FROM exchange_flow WHERE bucket_start_ms <= ?
			ORDER BY bucket_start_ms, rowid LIMIT ?)`, []any{flowCutoff, cleanupBatchSize}},
		{prompts, `UPDATE request_attempts SET message_text = NULL, message_bytes = NULL
			WHERE attempt_id IN (SELECT attempt_id FROM request_attempts
				WHERE message_text IS NOT NULL AND message_expires_at_ms <= ?
				ORDER BY message_expires_at_ms, attempt_id LIMIT ?)`, []any{now, cleanupBatchSize}},
		{responses, `DELETE FROM request_responses WHERE request_id IN (
				SELECT request_id FROM request_responses WHERE response_expires_at_ms <= ?
					AND NOT EXISTS (SELECT 1 FROM request_attempts a
						WHERE a.request_id = request_responses.request_id AND a.keep_reply = 1 AND a.keep_removed = 0)
				ORDER BY response_expires_at_ms, request_id LIMIT ?)`, []any{now, cleanupBatchSize}},
		{attempts, `DELETE FROM request_attempts WHERE attempt_id IN (
				SELECT attempt_id FROM request_attempts WHERE wait_active = 0
					AND status IN ('sent', 'queued', 'uncertain', 'definitely_failed')
					AND settled_at_ms <= ?1 AND retention_expires_at_ms <= ?2
					AND NOT EXISTS (SELECT 1 FROM request_responses
						WHERE request_responses.attempt_id = request_attempts.attempt_id
							AND (request_responses.response_expires_at_ms > ?2
								OR (request_attempts.keep_reply = 1 AND request_attempts.keep_removed = 0)))
					AND NOT (keep_reply = 1 AND keep_removed = 0 AND kept_capture_sequence IS NOT NULL)
				ORDER BY retention_expires_at_ms, attempt_id LIMIT ?3)`,
			[]any{settledCutoff, now, cleanupBatchSize}},
		{checklists, `DELETE FROM focus_checklists WHERE id IN (
			SELECT id FROM focus_checklists INDEXED BY focus_checklists_settled_cleanup
			WHERE state IN ('delivered', 'definitely_unsent') AND created_at_ms <= ?
				AND NOT EXISTS (SELECT 1 FROM focus_items WHERE checklist_id = focus_checklists.id)
			ORDER BY created_at_ms, id LIMIT ?)`, []any{settledCutoff, cleanupBatchSize}},
	}
	for _, step := range statements {
		if !step.due {
			continue
		}
		if _, err := r.exec(step.query, step.args...); err != nil {
			return err
		}
	}
	// Native requests.rs::delete_retained treats reclaim failure as advisory.
	_ = reclaimFreePages(r)
	return nil
}

// SQLite returns one row per reclaimed page. Drain the statement within the
// same writer, as native storage/compaction.rs::reclaim_free_pages does.
func reclaimFreePages(r records) error {
	var mode, freePages int
	if err := r.one("SELECT auto_vacuum,freelist_count FROM pragma_auto_vacuum(),pragma_freelist_count()").
		Scan(&mode, &freePages); err != nil {
		return err
	}
	if mode != 2 || freePages == 0 {
		return nil
	}
	rows, err := r.query("PRAGMA incremental_vacuum(" + strconv.Itoa(reclaimPageLimit) + ")")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
	}
	return rows.Err()
}

func expireAttempts(r records, now uint64) error {
	rows, err := r.query(`SELECT attempt_id, status, wait_active, cadence_reserved, h.request_id, h.to_id
		FROM request_attempts LEFT JOIN orchestration_talk_holds h USING(request_id) WHERE expires_at_ms <= ?
			AND (wait_active = 1 OR status IN ('prepared', 'sending'))
		ORDER BY expires_at_ms, attempt_id LIMIT ?`, now, cleanupBatchSize)
	if err != nil {
		return err
	}
	defer rows.Close()
	type expiration struct {
		core.AttemptTransition
		request   *core.RequestID
		recipient *core.IdentityID
	}
	var expired []expiration
	for rows.Next() {
		change := expiration{AttemptTransition: core.AttemptTransition{AtMs: now}}
		if err := rows.Scan(&change.AttemptID, &change.From, &change.ReleaseWait, &change.CadenceReserved, &change.request, &change.recipient); err != nil {
			return err
		}
		switch change.From {
		case core.AttemptPrepared:
			change.To, change.CadenceReserved = core.AttemptDefinitelyFailed, false
		case core.AttemptSending:
			change.To = core.AttemptUncertain
		}
		expired = append(expired, change)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	requests := requestRows{r}
	var zone string
	var revision uint64
	for _, change := range expired {
		if change.To == "" {
			if err := requests.ReleaseWait(change.AttemptID, now); err != nil {
				return err
			}
			continue
		}
		if change.From == core.AttemptPrepared && change.request != nil {
			// Keep the hold for history. Only the prepared -> failed
			// transition journals its expiry, in this same transaction.
			if zone == "" {
				if err := r.one(`SELECT COALESCE((SELECT revision FROM orchestration_settings WHERE id=1),0),
					COALESCE((SELECT time_zone FROM orchestration_settings WHERE id=1),'')`).Scan(&revision, &zone); err != nil {
					return err
				}
				if zone == "" {
					zone, err = jobcalendar.LocalZone()
					if err != nil {
						zone = "UTC"
					}
				}
			}
			if err := appendOrchJournal(r, core.OrchJournalEntry{
				RecordedAtMs: now, Subject: core.OrchJournalSubject{Kind: core.OrchSubjectRequest, ID: string(*change.request)},
				RecipientID: change.recipient, Action: core.OrchActionDelay, Outcome: core.OrchOutcomeFailed, Reason: "talk_hold_expired",
				ConfigurationRevision: revision, TimeZone: zone, Sources: []core.OrchDecisionSource{},
			}); err != nil {
				return err
			}
		}
		if err := changeAttempt(r, &change.AttemptTransition); err != nil {
			return err
		}
	}
	return nil
}
