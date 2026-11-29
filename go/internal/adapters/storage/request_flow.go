package storage

import (
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const exchangeFlowBucketMs = 30 * 60 * 1000

const (
	flowTalk   = "talk"
	flowReply  = "reply"
	flowResult = "result"
	flowAck    = "ack"
)

func exchangeFlowBucket(now uint64) uint64 {
	return now / exchangeFlowBucketMs * exchangeFlowBucketMs
}

// Unknown provenance uses the schema's empty key. The flow table never keeps
// message contents, display names or the operator who inspected a result.
func recordExchangeFlow(r records, sender, recipient *core.IdentityID, kind string, bytes, now uint64) error {
	_, err := r.exec(`INSERT INTO exchange_flow(sender_identity_id,recipient_identity_id,kind,bucket_start_ms,count,bytes)
		VALUES(COALESCE(?1,''),COALESCE(?2,''),?3,?4,1,?5)
		ON CONFLICT(sender_identity_id,recipient_identity_id,kind,bucket_start_ms)
		DO UPDATE SET count=exchange_flow.count+excluded.count,bytes=exchange_flow.bytes+excluded.bytes`,
		sender, recipient, kind, exchangeFlowBucket(now), bytes)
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
	_, err := r.exec(query, identity, exchangeFlowBucket(now), latest, now)
	return err
}
