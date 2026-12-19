package digesthistory

import (
	"context"
	"database/sql"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const (
	dayMillis     = 86_400_000
	retention     = 30 * dayMillis
	rawLimit      = 24 * 1024 * 1024
	decisionRows  = 30_000
	decisionBytes = 160
	usageBytes    = 128
)

// Maintain keeps compact membership totals while pruning raw evidence in
// native age order under the same writer transaction.
func (s *Store) Maintain(ctx context.Context, now uint64) error {
	if !core.ValidJSSafeInteger(now) {
		return invalid("Unsafe collection timestamp")
	}
	return s.write(ctx, func(conn *sql.Conn) error {
		return prune(ctx, conn, now, rawLimit)
	})
}

func prune(ctx context.Context, conn *sql.Conn, now, limit uint64) error {
	cutoff := now - min(now, retention)
	for _, statement := range []string{
		"DELETE FROM usage_minutes WHERE minute<?",
		"UPDATE members SET raw_from=MAX(raw_from,?)",
		"DELETE FROM events WHERE collected<?",
		"DELETE FROM decisions WHERE at_ms<?",
		"DELETE FROM timer_runs WHERE minute<?",
		"DELETE FROM polling_events WHERE at_ms<?",
	} {
		if _, err := conn.ExecContext(ctx, statement, cutoff); err != nil {
			return err
		}
	}
	var eventSize, usageCount, decisionCount, timerBytes, pollBytes uint64
	if err := conn.QueryRowContext(ctx, `SELECT
		(SELECT COALESCE(SUM(length(inputs)),0) FROM events),
		(SELECT COUNT(*) FROM usage_minutes),
		(SELECT COUNT(*) FROM decisions),
		(SELECT COALESCE(SUM(length(result)+length(rule)+96),0) FROM timer_runs),
		(SELECT COUNT(*)*256 FROM polling_events)`).Scan(&eventSize, &usageCount, &decisionCount, &timerBytes, &pollBytes); err != nil {
		return err
	}
	if decisionCount > decisionRows {
		if _, err := conn.ExecContext(ctx,
			"DELETE FROM decisions WHERE id NOT IN (SELECT id FROM decisions ORDER BY at_ms DESC,id DESC LIMIT ?)", decisionRows); err != nil {
			return err
		}
		decisionCount = decisionRows
	}
	raw := pollBytes + timerBytes + eventSize + usageCount*usageBytes + decisionCount*decisionBytes
	for raw > limit {
		var kind int
		var identity, checklist string
		var sequence int64
		var size uint64
		var settled *uint64
		if err := conn.QueryRowContext(ctx, `
			SELECT kind,identity,checklist,sequence,settled,size FROM (
			 SELECT 0 AS kind, '' AS identity, '' AS checklist, id AS sequence,
			        NULL AS settled, 160 AS size, at_ms AS age
			   FROM (SELECT id,at_ms FROM decisions ORDER BY at_ms,id LIMIT 1)
			 UNION ALL
			 SELECT 1,identity_id,'',minute,NULL,128,minute
			   FROM (SELECT identity_id,minute FROM usage_minutes ORDER BY minute LIMIT 1)
			 UNION ALL
			 SELECT 2,identity_id,checklist_id,sequence,settled,length(inputs),collected
			   FROM (SELECT * FROM events ORDER BY collected,sequence LIMIT 1)
			 UNION ALL
			 SELECT 3,'','',rowid,NULL,bytes,minute FROM
			   (SELECT rowid,length(result)+length(rule)+96 AS bytes,minute FROM timer_runs WHERE minute<? ORDER BY minute LIMIT 1)
			 UNION ALL
			 SELECT 4,'','',rowid,NULL,256,at_ms FROM
			   (SELECT rowid,at_ms FROM polling_events ORDER BY at_ms LIMIT 1)
			) ORDER BY age,kind LIMIT 1`, now-now%60000).Scan(&kind, &identity, &checklist, &sequence, &settled, &size); err != nil {
			return err
		}
		switch kind {
		case 4:
			if _, err := conn.ExecContext(ctx, "DELETE FROM polling_events WHERE rowid=?", sequence); err != nil {
				return err
			}
		case 3:
			if _, err := conn.ExecContext(ctx, "DELETE FROM timer_runs WHERE rowid=?", sequence); err != nil {
				return err
			}
		case 0:
			if _, err := conn.ExecContext(ctx, "DELETE FROM decisions WHERE id=?", sequence); err != nil {
				return err
			}
		case 1:
			if _, err := conn.ExecContext(ctx, "DELETE FROM usage_minutes WHERE identity_id=? AND minute=?", identity, sequence); err != nil {
				return err
			}
		case 2:
			if _, err := conn.ExecContext(ctx, "DELETE FROM events WHERE identity_id=? AND checklist_id=?", identity, checklist); err != nil {
				return err
			}
			from := now
			if settled != nil {
				from = *settled
			}
			const maximum = 9_007_199_254_740_991
			if _, err := conn.ExecContext(ctx, "UPDATE members SET raw_from=MAX(raw_from,?) WHERE id=?", min(from+1, maximum), identity); err != nil {
				return err
			}
		}
		raw -= min(raw, size)
	}
	_, err := conn.ExecContext(ctx, "DELETE FROM gaps WHERE through_ms<(SELECT MAX(0,through-?) FROM members WHERE id=gaps.identity_id)", 7*dayMillis)
	return err
}
