package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.ExchangeFlowReader = (*RequestService)(nil)

var errFlowEvidence = errors.New("invalid persisted exchange flow evidence")

func (s *RequestService) ReadExchangeFlow(ctx context.Context, windowMs uint64) (core.ExchangeFlowReport, error) {
	if windowMs == 0 || windowMs > core.ExchangeFlowMaxWindowMs {
		return core.ExchangeFlowReport{}, core.ErrExchangeFlowRange
	}
	var report core.ExchangeFlowReport
	err := s.transact(ctx, true, func(r records, now uint64) error {
		report = flowWindow(now, windowMs)
		return readFlowRows(r, &report)
	})
	return report, err
}

func flowWindow(now, windowMs uint64) core.ExchangeFlowReport {
	return core.ExchangeFlowReport{ObservedAtMs: now, SinceMs: core.ExchangeFlowBucket(now - min(now, windowMs))}
}

func readFlowRows(r records, report *core.ExchangeFlowReport) error {
	rows, err := scanRows(r, `SELECT NULLIF(sender_identity_id,''),NULLIF(recipient_identity_id,''),kind,bucket_start_ms,count,bytes
		FROM exchange_flow WHERE bucket_start_ms BETWEEN ?1 AND ?2
		ORDER BY bucket_start_ms,sender_identity_id,recipient_identity_id,kind`,
		decodeExchangeFlow, report.SinceMs, core.ExchangeFlowBucket(report.ObservedAtMs))
	report.Rows = rows
	return err
}

// BoardFlowWindow selects the rolling interval and its UTC bucket width.
type BoardFlowWindow struct {
	WindowMs, BucketMs uint64
}

// FlowRevision binds the session's last result to a store revision and a
// window. Fine rows can age out inside the leading bucket.
type FlowRevision struct {
	window                   BoardFlowWindow
	cursor, sampled, refresh uint64
}

// ReadBoardFlow checks the change cursor in the same snapshot as the rows.
// Migration 052 advances it on all flow writes, including same-key increments.
func (s *Storage) ReadBoardFlow(ctx context.Context, now uint64, window BoardFlowWindow, previous *FlowRevision) (core.ExchangeFlowReport, FlowRevision, error) {
	width := window.BucketMs
	if width == 0 || width > core.ExchangeFlowBucketMs || window.WindowMs < width || window.WindowMs > core.ExchangeFlowMaxWindowMs || window.WindowMs%width != 0 ||
		(width < core.ExchangeFlowBucketMs && window.WindowMs > 2*core.ExchangeFlowBucketMs) {
		return core.ExchangeFlowReport{}, FlowRevision{}, core.ErrExchangeFlowRange
	}
	cutoff := now - min(now, window.WindowMs)
	report := core.ExchangeFlowReport{ObservedAtMs: now, SinceMs: cutoff - cutoff%width}
	// The interval is a whole number of buckets, so both edges advance
	// together. Reject a clock rollback as well as the next rollover.
	next := FlowRevision{window: window, sampled: now, refresh: now - now%width + width}
	err := s.transact(ctx, true, func(r records) error {
		if err := r.one("SELECT value FROM change_cursor WHERE id=1").Scan(&next.cursor); err != nil {
			return err
		}
		if previous != nil && previous.window == window && previous.cursor == next.cursor &&
			now >= previous.sampled && now < previous.refresh {
			next = *previous
			return nil
		}
		if width == core.ExchangeFlowBucketMs {
			return readFlowRows(r, &report)
		}
		return readFineFlow(r, &report, cutoff, &next)
	})
	return report, next, err
}

// The minimum retention for both records is a day. The indexed expiry
// predicate bounds the preparation search because an attempt cannot expire
// before preparation. A final uses its own timestamp, even for an older talk.
// A clock rollback or a concurrent commit can put rows ahead of the sample.
// Keep those out of the counts and invalidate when the first becomes visible.
func readFineFlow(r records, report *core.ExchangeFlowReport, cutoff uint64, next *FlowRevision) error {
	rows, err := r.query(`WITH events(sender,recipient,kind,stamp,size) AS (
		SELECT originator_identity_id,recipient_identity_id,'talk',prepared_at_ms,message_bytes
		FROM request_attempts WHERE expires_at_ms>?1 AND prepared_at_ms>?1
		UNION ALL
		SELECT a.recipient_identity_id,a.originator_identity_id,'reply',f.submitted_at_ms,f.body_bytes
		FROM request_responses f JOIN request_attempts a ON a.attempt_id=f.attempt_id
		WHERE f.submitted_at_ms>?1
	)
	SELECT sender,recipient,kind,stamp-stamp%?2 AS bucket,COUNT(*),SUM(size),MIN(stamp)
	FROM events GROUP BY bucket,sender,recipient,kind,stamp>?3
	ORDER BY bucket,sender,recipient,kind`, cutoff, next.window.BucketMs, report.ObservedAtMs)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var row core.ExchangeFlowRow
		var first uint64
		if err := rows.Scan(&row.SenderIdentityID, &row.RecipientIdentityID, &row.Kind, &row.BucketStartMs, &row.Count, &row.Bytes, &first); err != nil {
			return err
		}
		if first > report.ObservedAtMs {
			next.refresh = min(next.refresh, first)
			continue
		}
		if !safeTime(row.Count) || !core.ValidJSSafeInteger(row.Bytes) {
			return errFlowEvidence
		}
		next.refresh = min(next.refresh, first+next.window.WindowMs)
		report.Rows = append(report.Rows, row)
	}
	return rows.Err()
}

func decodeExchangeFlow(row scanner) (core.ExchangeFlowRow, error) {
	var flow core.ExchangeFlowRow
	if err := row.Scan(&flow.SenderIdentityID, &flow.RecipientIdentityID, &flow.Kind, &flow.BucketStartMs, &flow.Count, &flow.Bytes); err != nil {
		return flow, err
	}
	if !flow.Kind.Valid() || !core.ValidJSSafeInteger(flow.BucketStartMs) || flow.BucketStartMs%core.ExchangeFlowBucketMs != 0 ||
		!safeTime(flow.Count) || !core.ValidJSSafeInteger(flow.Bytes) ||
		(flow.Kind == core.ExchangeFlowResult || flow.Kind == core.ExchangeFlowAck) && flow.Bytes != 0 {
		return flow, errFlowEvidence
	}
	return flow, nil
}

// Unknown provenance uses the schema's empty key. The flow table never keeps
// message contents, display names or the operator who inspected a result.
func recordExchangeFlow(r records, sender, recipient *core.IdentityID, kind core.ExchangeFlowKind, bytes, now uint64) error {
	_, err := r.exec(`INSERT INTO exchange_flow(sender_identity_id,recipient_identity_id,kind,bucket_start_ms,count,bytes)
		VALUES(COALESCE(?1,''),COALESCE(?2,''),?3,?4,1,?5)
		ON CONFLICT(sender_identity_id,recipient_identity_id,kind,bucket_start_ms)
		DO UPDATE SET count=exchange_flow.count+excluded.count,bytes=exchange_flow.bytes+excluded.bytes`,
		sender, recipient, kind, core.ExchangeFlowBucket(now), bytes)
	return err
}

func recordAckAllFlow(r records, scope attentionScope, identity core.IdentityID, latest, now uint64) error {
	// Group only newly covered, retained revisions before advancing the watermark.
	query := fmt.Sprintf(`INSERT INTO exchange_flow(sender_identity_id,recipient_identity_id,kind,bucket_start_ms,count,bytes)
		SELECT ?1,COALESCE(a.%[1]s,''),'ack',?2,COUNT(*),0 FROM request_attempts a
		JOIN %[2]s c ON c.identity_id=a.%[3]s
		WHERE a.%[3]s=?1 AND a.%[4]s>c.acknowledged_through AND a.%[4]s>a.%[5]s
		AND a.%[4]s<=?3 AND a.retention_expires_at_ms>?4 %[6]s
		GROUP BY COALESCE(a.%[1]s,'')
		ON CONFLICT(sender_identity_id,recipient_identity_id,kind,bucket_start_ms)
		DO UPDATE SET count=exchange_flow.count+excluded.count`, scope.peer, scope.counters, scope.owner,
		scope.revision, scope.acknowledged, scope.eligibilitySQL())
	_, err := r.exec(query, identity, core.ExchangeFlowBucket(now), latest, now)
	return err
}
