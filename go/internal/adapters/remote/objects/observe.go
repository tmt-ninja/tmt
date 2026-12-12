package objects

import (
	"context"
	"errors"
	"io"
)

type ReadPart struct {
	Offset, TotalBytes int64
	Bytes              []byte
}

type ListedObject struct {
	Object            ID
	Digest            [32]byte
	Length, AdoptedMS int64
}

func (h Handle) Status(ctx context.Context, id ID) (Transfer, error) {
	return run(ctx, h.inner, h.ext, func(o operation) (Transfer, error) {
		r, err := o.fetch(o.db, id)
		if errors.Is(err, ErrMissing) {
			return Transfer{State: NotObserved}, nil
		}
		if err != nil {
			return Transfer{}, err
		}
		return r.transfer(o.now()), nil
	})
}

const openNamespace = ` EXISTS(SELECT 1 FROM namespaces n WHERE n.extension=intents.extension
AND n.namespace=intents.namespace AND n.state='open')`

func (o operation) blob(k Key) (row, error) {
	return scan(o.db.QueryRowContext(o.ctx, `SELECT `+columns+` FROM intents
WHERE extension=? AND namespace=? AND object=? AND phase='committed' AND`+openNamespace, o.ext, k.Namespace[:], k.Object[:]))
}

func (h Handle) Stat(ctx context.Context, k Key) (Spec, error) {
	return run(ctx, h.inner, h.ext, func(o operation) (Spec, error) {
		release, err := o.hold(k.Namespace, nil, false)
		if err != nil {
			return Spec{}, err
		}
		defer release()
		r, err := o.blob(k)
		return r.Spec, err
	})
}

func (h Handle) List(ctx context.Context, ns ID, after *ID, limit uint32) ([]ListedObject, error) {
	return run(ctx, h.inner, h.ext, func(o operation) ([]ListedObject, error) {
		var lower []byte
		if after != nil {
			lower = after[:]
		}
		rows, err := collect(o.db.QueryContext(ctx, `SELECT `+columns+` FROM intents
WHERE extension=? AND namespace=? AND phase='committed' AND object>COALESCE(?,x'') AND`+openNamespace+`
ORDER BY object LIMIT ?`, o.ext, ns[:], lower, limit))
		if err != nil {
			return nil, err
		}
		result := make([]ListedObject, 0, len(rows))
		for _, r := range rows {
			result = append(result, ListedObject{r.Key.Object, r.Digest, r.Length, r.adopted})
		}
		return result, nil
	})
}

// A concurrent removal may fence or replace this key during I/O. Disclose
// only if the identical committed original still stands.
func (o operation) read(k Key, expected *Spec, consume func(io.ReaderAt, int64) error) error {
	release, err := o.hold(k.Namespace, nil, false)
	if err != nil {
		return err
	}
	defer release()
	r, err := o.blob(k)
	if err != nil {
		return err
	}
	if expected != nil && !r.Spec.equal(*expected) {
		return ErrConflict
	}
	dir, err := o.directory(false, "blobs", name(k.Namespace))
	if err != nil || dir == nil {
		return errors.Join(ErrUnavailable, err)
	}
	defer dir.Close()
	links := uint64(1)
	if r.staged {
		links = 2
	}
	f, err := payload(dir, k.Object, false, links)
	if err != nil || f == nil {
		return errors.Join(ErrUnavailable, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() != r.Length {
		return errors.Join(ErrUnavailable, err)
	}
	// Buffer bounded parts privately before rechecking. HTTP streams
	// instead need admission of the exact receipt before the first byte.
	if expected == nil {
		if err := consume(f, r.Length); err != nil {
			return err
		}
	}
	current, err := o.blob(k)
	if err != nil {
		return err
	}
	if !r.Spec.equal(current.Spec) {
		return ErrConflict
	}
	if expected != nil {
		if err := o.ctx.Err(); err != nil {
			return err
		}
		return consume(io.NewSectionReader(f, 0, r.Length), r.Length)
	}
	return nil
}

// WithCommitted lends a view of the exact receipt to the HTTP service.
// The callback owns continuing authorization and must not retain the view
// or re-enter the store. Close waits for it to finish.
func (h Handle) WithCommitted(ctx context.Context, expected Spec, consume func(io.ReaderAt, int64) error) error {
	_, err := run(ctx, h.inner, h.ext, func(o operation) (struct{}, error) {
		return struct{}{}, o.read(expected.Key, &expected, consume)
	})
	return err
}

func (h Handle) Read(ctx context.Context, k Key, offset int64, count int) (ReadPart, error) {
	return run(ctx, h.inner, h.ext, func(o operation) (ReadPart, error) {
		if count <= 0 || count > ChunkBytes || offset < 0 {
			return ReadPart{}, ErrInvalid
		}
		var part ReadPart
		err := o.read(k, nil, func(f io.ReaderAt, total int64) error {
			if offset > total || offset == total && total != 0 {
				return ErrInvalid
			}
			part = ReadPart{offset, total, make([]byte, min(int64(count), total-offset))}
			_, err := f.ReadAt(part.Bytes, offset)
			return err
		})
		return part, err
	})
}
