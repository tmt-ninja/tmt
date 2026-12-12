package objects

import (
	"context"
	"database/sql"
	"errors"
)

func (h Handle) RemoveObject(ctx context.Context, k Key, digest [32]byte, length int64) error {
	_, err := run(ctx, h.inner, h.ext, func(o operation) (struct{}, error) {
		return struct{}{}, o.removeObject(k, digest, length)
	})
	return err
}

func (o operation) removeObject(k Key, digest [32]byte, length int64) error {
	live, err := o.live(o.db, k)
	if errors.Is(err, ErrMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	release, err := o.hold(k.Namespace, &live.Intent, false)
	if err != nil {
		return err
	}
	defer release()
	var r row
	err = o.write(func(tx *sql.Tx) error {
		state, err := o.namespace(tx, k.Namespace)
		if err != nil || state != "open" {
			return err
		}
		r, err = o.live(tx, k)
		if errors.Is(err, ErrMissing) {
			return nil
		}
		if err != nil {
			return err
		}
		if r.Intent != live.Intent || r.Digest != digest || r.Length != length {
			return ErrConflict
		}
		switch r.phase {
		case "removing":
			return nil
		case "committed":
			r.phase = "removing"
			return changed(tx.ExecContext(o.ctx, "UPDATE intents SET phase='removing' WHERE extension=? AND intent=? AND phase='committed'", o.ext, r.Intent[:]))
		default:
			return ErrConflict
		}
	})
	if err != nil || r.phase != "removing" {
		return err
	}
	return o.finishObject(r)
}

func (o operation) finishObject(r row) error {
	if err := o.ctx.Err(); err != nil {
		return err
	}
	if err := o.unstage(r.Intent); err != nil {
		return err
	}
	dir, err := o.directory(false, "blobs", name(r.Key.Namespace))
	if err != nil {
		return err
	}
	if dir != nil {
		defer dir.Close()
	}
	if err := unlink(dir, r.Key.Object, false); err != nil {
		return err
	}
	return o.release(r, "deleted")
}

func (h Handle) RemoveNamespace(ctx context.Context, ns ID) error {
	_, err := run(ctx, h.inner, h.ext, func(o operation) (struct{}, error) {
		return struct{}{}, o.removeNamespace(ns)
	})
	return err
}

func (o operation) removeNamespace(ns ID) error {
	var state string
	err := o.write(func(tx *sql.Tx) error {
		var err error
		state, err = o.namespace(tx, ns)
		if err != nil {
			return err
		}
		switch state {
		case "removed", "removing":
			return nil
		case "open":
			return changed(tx.ExecContext(o.ctx, "UPDATE namespaces SET state='removing' WHERE extension=? AND namespace=?", o.ext, ns[:]))
		default:
			if err := o.reserve(tx, ns, true, nil); err != nil {
				return err
			}
			_, err = tx.ExecContext(o.ctx, "INSERT INTO namespaces VALUES (?,?,'removing')", o.ext, ns[:])
			return err
		}
	})
	if err != nil || state == "removed" {
		return err
	}
	return o.finishNamespace(ns)
}

// Commit the fence before waiting for holders. Remove only ledger names.
// A foreign entry prevents rmdir and therefore every release below.
func (o operation) finishNamespace(ns ID) error {
	release, err := o.hold(ns, nil, true)
	if err != nil {
		return err
	}
	defer release()
	state, err := o.namespace(o.db, ns)
	if err != nil || state != "removing" {
		return err
	}
	rows, err := collect(o.db.QueryContext(o.ctx, `SELECT `+columns+` FROM intents
WHERE extension=? AND namespace=? AND phase NOT IN (`+terminal+`) ORDER BY adopted_ms,intent`, o.ext, ns[:]))
	if err != nil {
		return err
	}
	for _, r := range rows {
		if err := o.transition(r, "removing"); err != nil {
			return err
		}
	}
	stage, err := o.directory(false, "staging")
	if err != nil {
		return err
	}
	if stage != nil {
		defer stage.Close()
	}
	blobs, err := o.directory(false, "blobs")
	if err != nil {
		return err
	}
	if blobs != nil {
		defer blobs.Close()
	}
	dir, err := o.directory(false, "blobs", name(ns))
	if err != nil {
		return err
	}
	if dir != nil {
		defer dir.Close()
	}
	for _, r := range rows {
		if err := o.ctx.Err(); err != nil {
			return err
		}
		if err := unlink(stage, r.Intent, false); err != nil {
			return err
		}
		if err := unlink(dir, r.Key.Object, false); err != nil {
			return err
		}
	}
	if err := unlink(blobs, ns, true); err != nil {
		return err
	}
	// Bound each rollback journal even for a full namespace.
	for {
		result, err := o.db.ExecContext(o.ctx, `UPDATE intents SET phase='deleted',payload_charged=0,entry_held=0,staged=0
WHERE extension=?1 AND phase='removing' AND intent IN (
SELECT intent FROM intents WHERE extension=?1 AND namespace=?2 AND phase='removing' LIMIT 8)`, o.ext, ns[:])
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n < 8 {
			break
		}
	}
	return changed(o.db.ExecContext(o.ctx, `UPDATE namespaces SET state='removed'
WHERE extension=?1 AND namespace=?2 AND state='removing' AND NOT EXISTS(
SELECT 1 FROM intents WHERE extension=?1 AND namespace=?2 AND phase NOT IN (`+terminal+`))`, o.ext, ns[:]))
}
