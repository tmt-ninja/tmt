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
		report.ObservedAtMs = now
		report.SinceMs = core.ExchangeFlowBucket(now - min(now, windowMs))
		rows, err := scanRows(r, `SELECT NULLIF(sender_identity_id,''),NULLIF(recipient_identity_id,''),kind,bucket_start_ms,count,bytes
			FROM exchange_flow WHERE bucket_start_ms BETWEEN ?1 AND ?2
			ORDER BY bucket_start_ms,sender_identity_id,recipient_identity_id,kind`,
			decodeExchangeFlow, report.SinceMs, core.ExchangeFlowBucket(now))
		if err != nil {
			return err
		}
		report.Rows = rows
		return nil
	})
	if err != nil {
		return core.ExchangeFlowReport{}, err
	}
	return report, nil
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
