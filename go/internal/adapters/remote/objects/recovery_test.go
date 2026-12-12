package objects

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecoveryAndRemoval(t *testing.T) {
	f := setup(t)
	b := data(32771, 9)
	s := spec(1, 1, 2, b)
	_, err := f.Begin(f.ctx, s)
	check(t, err)
	_, err = f.Append(f.ctx, s.Intent, 0, b[:3])
	refusal(t, err, ErrInvalid)
	absent(t, f.stage(s))
	_, err = f.Append(f.ctx, s.Intent, 0, b[:32768])
	check(t, err)
	f.close()
	check(t, os.WriteFile(f.stage(s), b, 0600))
	check(t, f.open())
	want(t, read(t, f.stage(s)), b[:32768])
	_, err = f.Append(f.ctx, s.Intent, 0, b[:32768])
	check(t, err)
	_, err = f.Append(f.ctx, s.Intent, 0, data(32768, 8))
	refusal(t, err, ErrConflict)
	_, err = f.Append(f.ctx, s.Intent, 1, b[32768:])
	check(t, err)
	_, err = f.Commit(f.ctx, s.Intent)
	check(t, err)
	other := spec(2, 1, 1, nil)
	f.upload(other, nil)
	list, err := f.List(f.ctx, s.Key.Namespace, nil, 1)
	check(t, err)
	want(t, list, []ListedObject{{other.Key.Object, other.Digest, 0, f.now}})
	list, err = f.List(f.ctx, s.Key.Namespace, &other.Key.Object, 1)
	check(t, err)
	want(t, list, []ListedObject{{s.Key.Object, s.Digest, s.Length, f.now}})
	before := f.usage()
	refusal(t, f.RemoveObject(f.ctx, s.Key, other.Digest, s.Length), ErrConflict)
	want(t, f.usage(), before)
	wrong := s
	wrong.Intent = other.Intent
	refusal(t, f.WithCommitted(f.ctx, wrong, func(io.ReaderAt, int64) error { t.Fatal("wrong receipt disclosed"); return nil }), ErrConflict)
	check(t, f.WithCommitted(f.ctx, s, func(reader io.ReaderAt, n int64) error {
		want(t, n, s.Length)
		body := make([]byte, n)
		_, err := reader.ReadAt(body, 0)
		check(t, err)
		want(t, body, b)
		return nil
	}))
	// A per-object removal can finish while the bounded read is buffered.
	// The second ledger check must withhold the now-deleted original.
	o := operation{f.inner, f.ctx, "alpha"}
	err = o.read(s.Key, nil, func(reader io.ReaderAt, n int64) error {
		part := make([]byte, 5)
		_, err := reader.ReadAt(part, 0)
		check(t, err)
		want(t, part, b[:5])
		return f.RemoveObject(f.ctx, s.Key, s.Digest, s.Length)
	})
	refusal(t, err, ErrMissing)
	absent(t, f.final(s))
	check(t, f.RemoveObject(f.ctx, s.Key, s.Digest, s.Length))
	want(t, f.usage(), Usage{20480 + 4608 + 2*8192, 1, 0, 2})
	tr, err := f.Begin(f.ctx, s)
	check(t, err)
	want(t, tr.State, Unavailable)
	f.close()
	f.damage("UPDATE intents SET phase='removing' WHERE phase='committed'")
	check(t, f.open())
	absent(t, f.final(other))
	want(t, f.usage().Entries, uint32(0))
	reused := spec(3, 1, 2, b)
	f.upload(reused, b)
	check(t, f.RemoveNamespace(f.ctx, s.Key.Namespace))
	_, err = f.Begin(f.ctx, spec(4, 1, 2, b))
	refusal(t, err, ErrConflict)
}

func TestUnmeasurablePublicationStopsNewAdoption(t *testing.T) {
	f := setup(t)
	b := []byte("durable")
	s := spec(1, 1, 1, b)
	_, err := f.Begin(f.ctx, s)
	check(t, err)
	_, err = f.Append(f.ctx, s.Intent, 0, b)
	check(t, err)
	outside := filepath.Join(f.root, "outside")
	check(t, os.Mkdir(outside, 0700))
	check(t, os.Symlink(outside, filepath.Join(f.tree, "blobs")))
	_, err = f.Commit(f.ctx, s.Intent)
	refusal(t, err, ErrUnavailable)
	tr, err := f.Status(f.ctx, s.Intent)
	check(t, err)
	want(t, tr.State, Unknown)
	beta, err := f.local.Handle("beta")
	check(t, err)
	_, err = beta.Begin(f.ctx, s)
	refusal(t, err, ErrUnavailable)
	f.close()
	refusal(t, f.open(), ErrUnavailable)
	entries, err := os.ReadDir(outside)
	check(t, err)
	want(t, len(entries), 0)
	check(t, os.Remove(filepath.Join(f.tree, "blobs")))
	check(t, f.open())
	want(t, read(t, f.final(s)), b)
}

func TestConcurrentReservation(t *testing.T) {
	f := fresh(t)
	f.q.ActiveIntents = 1
	check(t, f.open())
	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	start := make(chan struct{})
	results := make(chan error, 2)
	for _, i := range []byte{1, 2} {
		go func() { <-start; _, err := f.Begin(ctx, spec(i, i, i, nil)); results <- err }()
	}
	close(start)
	a, b := <-results, <-results
	if a != nil {
		a, b = b, a
	}
	check(t, a)
	refusal(t, b, Capacity("active intents"))
	want(t, f.usage(), Usage{20480 + 4608 + 8192, 1, 1, 1})
	idle, err := f.local.TransfersIdle(ctx)
	check(t, err)
	want(t, idle, false)
}
