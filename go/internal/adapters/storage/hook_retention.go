package storage

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

const hookRetentionMs = 30 * core.RetentionDayMs

// Follow native hook_queue/capture.rs::prune_hook_receipts and
// hook_queue.rs::begin_retention. Core commits before the queue cursor and
// the queue writer stays held across that commit.
func (s *Storage) pruneHookReceipts(ctx context.Context, now uint64) (err error) {
	if now < hookRetentionMs {
		return nil
	}
	// Native opens a second Core connection for this. Its first statement
	// loads the whole schema again, which cost every talk and x show about
	// 3 ms (#7907). The request's own connection is idle after its commit;
	// it serves here with the same zero writer wait, restored afterwards.
	if s.db.Stats().InUse != 0 {
		return &BusyError{cause: errors.New("the Core connection is in use")}
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var wait int64
	if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&wait); err != nil {
		return err
	}
	if err := setBusyTimeout(ctx, conn, 0); err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, setBusyTimeout(context.WithoutCancel(ctx), conn, time.Duration(wait)*time.Millisecond))
	}()
	root := home.Root{Dir: filepath.Dir(s.path), Database: s.path, TrialNative: s.trial != nil}

	var queue *HookQueue
	var queueConn *sql.Conn
	var queueTx *sql.Tx
	defer func() {
		if queueTx != nil {
			_ = queueTx.Rollback()
		}
		if queueConn != nil {
			_ = queueConn.Close()
		}
		if queue != nil {
			_ = queue.Close()
		}
	}()
	defer sys.HoldSuspend()()
	err = transactOn(ctx, s.beginOn(conn), false, func(main records) error {
		queue, err = OpenHookQueue(ctx, root, 0)
		if err != nil {
			return nil
		}
		queueConn, err = queue.db.Conn(ctx)
		if err != nil {
			return nil
		}
		queueTx, err = queue.beginWriteOn(ctx, queueConn)
		if err != nil {
			return nil
		}
		return pruneHookQueueRows(main, records{ctx: ctx, tx: queueTx}, now-hookRetentionMs)
	})
	if err != nil || queueTx == nil {
		return err
	}
	return queueTx.Commit()
}

type hookRetentionPosition struct {
	at  int64
	key string
}

type hookRetentionRow struct {
	hookRetentionPosition
	batch string
}

func pruneHookQueueRows(main, queue records, cutoff uint64) error {
	var receiptPosition, batchPosition hookRetentionPosition
	if err := queue.one("SELECT receipt_ms,receipt_id,batch_ms,batch_key FROM hook_retention_scan WHERE id=1").
		Scan(&receiptPosition.at, &receiptPosition.key, &batchPosition.at, &batchPosition.key); err != nil {
		return err
	}

	receipts, err := scanRows(main, `SELECT committed_ms,event_id FROM hook_capture_receipts
		WHERE committed_ms<=?1 AND (committed_ms,event_id)>(?2,?3)
		ORDER BY committed_ms,event_id LIMIT ?4`, func(row scanner) (hookRetentionRow, error) {
		var v hookRetentionRow
		err := row.Scan(&v.at, &v.key)
		return v, err
	}, cutoff, receiptPosition.at, receiptPosition.key, cleanupBatchSize)
	if err != nil {
		return err
	}
	for _, receipt := range receipts {
		var queued bool
		if err := queue.one("SELECT EXISTS(SELECT 1 FROM hook_writes WHERE event_id=?)", receipt.key).Scan(&queued); err != nil {
			return err
		}
		if !queued {
			if _, err := main.exec("DELETE FROM hook_capture_receipts WHERE event_id=?", receipt.key); err != nil {
				return err
			}
		}
	}

	if _, err := queue.exec(`DELETE FROM invalid_hook_writes WHERE event_id IN (
		SELECT event_id FROM invalid_hook_writes WHERE quarantined_ms<=?
		ORDER BY quarantined_ms,event_id LIMIT ?)`, cutoff, cleanupBatchSize); err != nil {
		return err
	}

	batches, err := scanRows(queue, `SELECT created_ms,turn_key,batch_id FROM provisional_batches
		WHERE created_ms<=?1 AND (created_ms,turn_key)>(?2,?3)
		ORDER BY created_ms,turn_key LIMIT ?4`, func(row scanner) (hookRetentionRow, error) {
		var v hookRetentionRow
		err := row.Scan(&v.at, &v.key, &v.batch)
		return v, err
	}, cutoff, batchPosition.at, batchPosition.key, cleanupBatchSize)
	if err != nil {
		return err
	}
	for _, batch := range batches {
		var finished, queued bool
		if err := main.one("SELECT NOT EXISTS(SELECT 1 FROM capture_batches WHERE id=? AND closed_ms IS NULL)", batch.batch).Scan(&finished); err != nil {
			return err
		}
		if err := queue.one("SELECT EXISTS(SELECT 1 FROM hook_writes WHERE provisional_batch=?)", batch.batch).Scan(&queued); err != nil {
			return err
		}
		if finished && !queued {
			if _, err := queue.exec("DELETE FROM provisional_batches WHERE turn_key=?", batch.key); err != nil {
				return err
			}
		}
	}
	receiptPosition = nextHookRetentionPosition(receipts)
	batchPosition = nextHookRetentionPosition(batches)
	_, err = queue.exec(`UPDATE hook_retention_scan SET receipt_ms=?,receipt_id=?,batch_ms=?,batch_key=? WHERE id=1`,
		receiptPosition.at, receiptPosition.key, batchPosition.at, batchPosition.key)
	return err
}

func nextHookRetentionPosition(batch []hookRetentionRow) hookRetentionPosition {
	if len(batch) == cleanupBatchSize {
		return batch[len(batch)-1].hookRetentionPosition
	}
	return hookRetentionPosition{at: -1}
}
