package objects

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"math"
	"os"

	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func trim(f *os.File, n int64) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() < n {
		return ErrUnavailable
	}
	if info.Size() == n {
		return nil
	}
	if err := f.Truncate(n); err != nil {
		return err
	}
	return f.Sync()
}

func (o operation) verify(f *os.File, r row, allowTail bool) error {
	if allowTail {
		if err := trim(f, r.Length); err != nil {
			return err
		}
	} else {
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if info.Size() != r.Length {
			return ErrInvalid
		}
	}
	hash := sha256.New()
	buf := make([]byte, ChunkBytes)
	for offset := int64(0); offset < r.Length; offset += ChunkBytes {
		if err := o.ctx.Err(); err != nil {
			return err
		}
		part := buf[:min(ChunkBytes, r.Length-offset)]
		if _, err := f.ReadAt(part, offset); err != nil {
			return err
		}
		hash.Write(part)
	}
	if !bytes.Equal(hash.Sum(nil), r.Digest[:]) {
		return ErrInvalid
	}
	return nil
}

func (o operation) accountingFailure(err error) error {
	o.unmeasured.Store(true)
	return errors.Join(ErrUnavailable, err)
}

// Only count a shared inode once. A sparse file still costs at least its
// rounded length and a preallocated file at least its allocated blocks.
func (o operation) unknown(r row, files ...*os.File) error {
	var total int64
	var seen []os.FileInfo
	for _, f := range files {
		if f == nil {
			continue
		}
		info, err := f.Stat()
		if err != nil {
			return o.accountingFailure(err)
		}
		if len(seen) > 0 && os.SameFile(seen[0], info) {
			continue
		}
		seen = append(seen, info)
		_, blocks, err := sys.FileAllocation(f)
		if err != nil || blocks < 0 || blocks > math.MaxInt64/512 {
			return o.accountingFailure(err)
		}
		size := max(info.Size(), blocks*512)
		if size > math.MaxInt64-(block-1) || rounded(size) > math.MaxInt64-total {
			return o.accountingFailure(nil)
		}
		total += rounded(size)
	}
	err := changed(o.db.ExecContext(o.ctx, `UPDATE intents SET phase='unknown',payload_charged=max(payload_charged,?)
WHERE extension=? AND intent=? AND phase IN ('committing','staging')`, total, o.ext, r.Intent[:]))
	if err != nil {
		return o.accountingFailure(err)
	}
	return nil
}

func (o operation) publish(r row) error {
	if err := o.ctx.Err(); err != nil {
		return err
	}
	stage, err := o.directory(true, "staging")
	if err != nil {
		return o.accountingFailure(err)
	}
	defer stage.Close()
	dest, err := o.directory(true, "blobs", name(r.Key.Namespace))
	if err != nil {
		return o.accountingFailure(err)
	}
	defer dest.Close()
	for {
		if err := o.ctx.Err(); err != nil {
			return err
		}
		err := o.link(r, stage, dest)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return err
		}
		break
	}
	if err := dest.Sync(); err != nil {
		return err
	}
	if err := o.transition(r, "committed"); err != nil {
		return err
	}
	// The receipt already stands. A failed cleanup leaves staged=1 for reopen.
	if err := unlink(stage, r.Intent, false); err == nil {
		_ = o.clearStaged(r)
	}
	return nil
}

func (o operation) clearStaged(r row) error {
	return changed(o.db.ExecContext(o.ctx, "UPDATE intents SET staged=0 WHERE extension=? AND intent=? AND phase='committed'", o.ext, r.Intent[:]))
}

// A create-only link can lose a race. Re-examine both names on EEXIST.
// Content equality alone never establishes ownership of the destination.
func (o operation) link(r row, stage, dest *os.File) error {
	a, err := payload(stage, r.Intent, false, 2)
	if err != nil {
		return o.accountingFailure(err)
	}
	if a != nil {
		defer a.Close()
	}
	b, err := payload(dest, r.Key.Object, false, 2)
	if err != nil {
		return o.accountingFailure(err)
	}
	if b != nil {
		defer b.Close()
	}
	uncertain := func() error { return errors.Join(ErrUnavailable, o.unknown(r, a, b)) }
	if a == nil {
		return uncertain()
	}
	if b != nil {
		x, err := a.Stat()
		if err != nil {
			return o.accountingFailure(err)
		}
		y, err := b.Stat()
		if err != nil {
			return o.accountingFailure(err)
		}
		if !os.SameFile(x, y) {
			return uncertain()
		}
	} else {
		links, _, err := sys.FileAllocation(a)
		if err != nil || links != 1 {
			return o.accountingFailure(err)
		}
	}
	if err := o.verify(a, r, b == nil); errors.Is(err, ErrInvalid) {
		return uncertain()
	} else if err != nil {
		return err
	}
	if b != nil {
		return nil
	}
	if err := o.ctx.Err(); err != nil {
		return err
	}
	return sys.LinkEntry(stage, name(r.Intent), dest, name(r.Key.Object))
}
