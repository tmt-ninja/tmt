package objects

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"math"
)

func (r row) progress() Progress { return Progress{r.Intent, r.next, r.received} }

func (r row) transfer(now int64) Transfer {
	t := Transfer{Original: r.Spec, AdoptedMS: r.adopted, ExpiresMS: r.expires}
	switch r.phase {
	case "staging":
		if now >= r.expires {
			t.State = Expired
		} else {
			t.State = Pending
			t.Progress = r.progress()
		}
	case "committed":
		t.State = Committed
	case "committing", "unknown":
		t.State = Unknown
	case "discarding", "discarded":
		t.State = Discarded
	case "expiring", "expired":
		t.State = Expired
	default:
		t.State = Unavailable
	}
	return t
}

func (h Handle) Begin(ctx context.Context, s Spec) (Transfer, error) {
	return run(ctx, h.inner, h.ext, func(o operation) (Transfer, error) {
		if s.Length < 0 || s.Length > MaxPayloadBytes || len(s.Binding) > MaxBindingBytes {
			return Transfer{}, ErrInvalid
		}
		release, err := o.hold(s.Key.Namespace, &s.Intent, false)
		if err != nil {
			return Transfer{}, err
		}
		defer release()
		var r row
		now := o.now()
		err = o.write(func(tx *sql.Tx) error {
			var err error
			r, err = o.fetch(tx, s.Intent)
			if err == nil {
				if !r.Spec.equal(s) {
					return ErrConflict
				}
				return nil
			}
			if !errors.Is(err, ErrMissing) {
				return err
			}
			ns := s.Key.Namespace
			state, err := o.namespace(tx, ns)
			if err != nil {
				return err
			}
			if state != "" && state != "open" {
				return ErrConflict
			}
			if _, err := o.live(tx, s.Key); err == nil {
				return ErrConflict
			} else if !errors.Is(err, ErrMissing) {
				return err
			}
			if err := o.reserve(tx, ns, state == "", &s); err != nil {
				return err
			}
			if state == "" {
				if _, err := tx.ExecContext(ctx, "INSERT INTO namespaces VALUES (?,?,'open')", o.ext, ns[:]); err != nil {
					return err
				}
			}
			if now < 0 || now > math.MaxInt64-stagingMS {
				return ErrUnavailable
			}
			_, err = tx.ExecContext(ctx, `INSERT INTO intents VALUES (?,?,?,?,?,?,COALESCE(?,x''),?,?,'staging',0,0,?,1,1)`,
				o.ext, s.Intent[:], ns[:], s.Key.Object[:], s.Digest[:], s.Length, s.Binding, now, now+stagingMS, rounded(s.Length))
			if err != nil {
				return err
			}
			r, err = o.fetch(tx, s.Intent)
			return err
		})
		if err != nil {
			return Transfer{}, err
		}
		if r.phase == "staging" && now >= r.expires {
			if err := o.mark(&r, "expiring"); err != nil {
				return Transfer{}, err
			}
		}
		if r.phase == "expiring" || r.phase == "discarding" {
			err = o.finishClose(r)
		}
		return r.transfer(now), err
	})
}

func (o operation) mark(r *row, phase string) error {
	if err := o.transition(*r, phase); err != nil {
		return err
	}
	r.phase = phase
	return nil
}

// Re-read the immutable identity after waiting for any earlier holder.
func withIntent[T any](o operation, id ID, f func(row) (T, error)) (T, error) {
	var zero T
	r, err := o.fetch(o.db, id)
	if err != nil {
		return zero, err
	}
	release, err := o.hold(r.Key.Namespace, &id, false)
	if err != nil {
		return zero, err
	}
	defer release()
	r, err = o.fetch(o.db, id)
	if err != nil {
		return zero, err
	}
	return f(r)
}

func (o operation) gate(r row, commit bool) error {
	if r.phase != "staging" {
		return ErrConflict
	}
	if o.now() >= r.expires {
		if err := o.mark(&r, "expiring"); err != nil {
			return err
		}
		if err := o.finishClose(r); err != nil {
			return err
		}
		return ErrConflict
	}
	state, err := o.namespace(o.db, r.Key.Namespace)
	if err != nil {
		return err
	}
	if state != "open" || commit && r.received != r.Length {
		return ErrConflict
	}
	return nil
}

func (h Handle) Append(ctx context.Context, id ID, index uint32, data []byte) (Progress, error) {
	return run(ctx, h.inner, h.ext, func(o operation) (Progress, error) {
		return withIntent(o, id, func(r row) (Progress, error) { return o.appendPart(r, index, data) })
	})
}

func (o operation) appendPart(r row, index uint32, data []byte) (Progress, error) {
	if err := o.gate(r, false); err != nil {
		return Progress{}, err
	}
	offset := int64(index) * ChunkBytes
	if index > r.next || offset >= r.Length {
		return Progress{}, ErrConflict
	}
	if int64(len(data)) != min(ChunkBytes, r.Length-offset) {
		if index < r.next {
			return Progress{}, ErrConflict
		}
		return Progress{}, ErrInvalid
	}
	f, err := o.staging(r.Intent, index == r.next)
	if err != nil || f == nil {
		return Progress{}, errors.Join(ErrUnavailable, err)
	}
	defer f.Close()
	if index < r.next {
		stored := make([]byte, len(data))
		if _, err := f.ReadAt(stored, offset); err != nil {
			return Progress{}, err
		}
		if !bytes.Equal(stored, data) {
			return Progress{}, ErrConflict
		}
		return r.progress(), nil
	}
	if err := trim(f, r.received); err != nil {
		return Progress{}, err
	}
	if err := o.ctx.Err(); err != nil {
		return Progress{}, err
	}
	if _, err := f.WriteAt(data, r.received); err != nil {
		return Progress{}, err
	}
	if err := f.Sync(); err != nil {
		return Progress{}, err
	}
	err = changed(o.db.ExecContext(o.ctx, `UPDATE intents SET next_index=next_index+1,received=received+?
WHERE extension=? AND intent=? AND phase='staging' AND next_index=? AND received=?
AND EXISTS(SELECT 1 FROM namespaces WHERE extension=? AND namespace=? AND state='open')`,
		len(data), o.ext, r.Intent[:], r.next, r.received, o.ext, r.Key.Namespace[:]))
	r.next++
	r.received += int64(len(data))
	return r.progress(), err
}

func (h Handle) Commit(ctx context.Context, id ID) (Spec, error) {
	return run(ctx, h.inner, h.ext, func(o operation) (Spec, error) {
		return withIntent(o, id, func(r row) (Spec, error) {
			switch r.phase {
			case "committed":
				return r.Spec, nil
			case "committing":
				return r.Spec, o.publish(r)
			case "unknown":
				return Spec{}, ErrUnavailable
			}
			if err := o.gate(r, true); err != nil {
				return Spec{}, err
			}
			f, err := o.staging(id, r.Length == 0)
			if err != nil || f == nil {
				return Spec{}, errors.Join(ErrUnavailable, err)
			}
			err = o.verify(f, r, true)
			if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
				return Spec{}, err
			}
			// Recheck expiry after verification and the fence in the adoption statement.
			if err := o.gate(r, true); err != nil {
				return Spec{}, err
			}
			err = changed(o.db.ExecContext(ctx, `UPDATE intents SET phase='committing'
WHERE extension=? AND intent=? AND phase='staging' AND received=payload_bytes
AND EXISTS(SELECT 1 FROM namespaces WHERE extension=? AND namespace=? AND state='open')`,
				o.ext, id[:], o.ext, r.Key.Namespace[:]))
			if err != nil {
				return Spec{}, err
			}
			r.phase = "committing"
			return r.Spec, o.publish(r)
		})
	})
}

func (h Handle) Discard(ctx context.Context, id ID) error {
	_, err := run(ctx, h.inner, h.ext, func(o operation) (struct{}, error) {
		return withIntent(o, id, func(r row) (struct{}, error) {
			switch r.phase {
			case "discarded", "expired":
				return struct{}{}, nil
			case "staging":
				if err := o.mark(&r, "discarding"); err != nil {
					return struct{}{}, err
				}
			case "discarding", "expiring":
			default:
				return struct{}{}, ErrConflict
			}
			return struct{}{}, o.finishClose(r)
		})
	})
	return err
}

func (o operation) finishClose(r row) error {
	if err := o.ctx.Err(); err != nil {
		return err
	}
	if err := o.unstage(r.Intent); err != nil {
		return err
	}
	if r.phase == "expiring" {
		return o.release(r, "expired")
	}
	return o.release(r, "discarded")
}
