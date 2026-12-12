package objects

import (
	"bytes"
	"database/sql"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
)

func TestUnsafeTree(t *testing.T) {
	for _, level := range []string{"extension", "objects", "staging", "blobs", "namespace", "payload", "staged payload"} {
		for _, attack := range []string{"symlink", "mode"} {
			t.Run(level+"/"+attack, func(t *testing.T) {
				f := setup(t)
				b := data(65536, 3)
				s, p := spec(1, 1, 1, b), spec(2, 1, 2, b)
				f.upload(s, b)
				_, err := f.Begin(f.ctx, p)
				check(t, err)
				_, err = f.Append(f.ctx, p.Intent, 0, b[:32768])
				check(t, err)
				outside := filepath.Join(f.root, "outside")
				check(t, os.Mkdir(outside, 0700))
				secret := filepath.Join(outside, "secret")
				check(t, os.WriteFile(secret, []byte("outside bytes"), 0600))
				before := snapshot(t, outside)
				target := map[string]string{"extension": filepath.Dir(f.tree), "objects": f.tree, "staging": filepath.Dir(f.stage(p)), "blobs": filepath.Join(f.tree, "blobs"), "namespace": filepath.Dir(f.final(s)), "payload": f.final(s), "staged payload": f.stage(p)}[level]
				link, mode := outside, os.FileMode(0755)
				if level == "payload" || level == "staged payload" {
					link, mode = secret, 0644
				}
				if attack == "symlink" {
					check(t, os.Rename(target, target+".moved"))
					check(t, os.Symlink(link, target))
				} else {
					check(t, os.Chmod(target, mode))
				}
				if level != "staging" && level != "staged payload" {
					_, err := f.Read(f.ctx, s.Key, 0, 8)
					refusal(t, err, ErrUnavailable)
				}
				staging := level != "blobs" && level != "namespace" && level != "payload"
				if staging {
					_, err := f.Append(f.ctx, p.Intent, 1, b[32768:])
					refusal(t, err, ErrUnavailable)
				}
				want(t, snapshot(t, outside), before)
				tr, err := f.Status(f.ctx, p.Intent)
				check(t, err)
				want(t, tr.State, Pending)
				want(t, tr.Progress, Progress{p.Intent, 1, 32768})
				f.close()
				if staging {
					refusal(t, f.open(), ErrUnavailable)
				} else {
					check(t, f.open())
					_, err := f.Read(f.ctx, s.Key, 0, 8)
					refusal(t, err, ErrUnavailable)
				}
				want(t, snapshot(t, outside), before)
			})
		}
	}
}

func TestHardLinkAlias(t *testing.T) {
	f := setup(t)
	b := data(64, 4)
	s := spec(1, 1, 1, b)
	f.upload(s, b)
	part, err := f.Read(f.ctx, s.Key, 0, 8)
	check(t, err)
	want(t, part.Bytes, b[:8])
	alias := filepath.Join(f.root, "alias")
	check(t, os.Link(f.final(s), alias))
	_, err = f.Read(f.ctx, s.Key, 0, 8)
	refusal(t, err, ErrUnavailable)
	want(t, read(t, alias), b)
}

func TestForeignEntry(t *testing.T) {
	f := setup(t)
	b := data(64, 5)
	s := spec(1, 1, 1, b)
	f.upload(s, b)
	dir := filepath.Dir(f.final(s))
	foreign := filepath.Join(dir, "foreign")
	check(t, os.WriteFile(foreign, []byte("not ours"), 0600))
	before := f.usage()
	refusal(t, f.RemoveNamespace(f.ctx, s.Key.Namespace), ErrUnavailable)
	want(t, string(read(t, foreign)), "not ours")
	_, err := f.Stat(f.ctx, s.Key)
	refusal(t, err, ErrMissing)
	want(t, f.usage(), before)
	f.close()
	refusal(t, f.open(), ErrUnavailable)
	check(t, os.Remove(foreign))
	check(t, f.open())
	want(t, f.usage(), Usage{8192 + 4608 + 20480, 0, 0, 1})
	absent(t, dir)
}

func ledgerFixture(t *testing.T) *fixture {
	f := setup(t)
	b := []byte("abc")
	f.upload(spec(1, 1, 1, b), b)
	f.close()
	return f
}

// Out-of-band corruption uses the same private connection setup but no
// backend validation. Close it before production readiness.
func (f *fixture) damage(statement string) {
	l, err := f.store.OpenObjectLedger(f.ctx)
	check(f.t, err)
	check(f.t, l.Use(func(db *sql.DB, _ string) error { _, err := db.ExecContext(f.ctx, statement); return err }))
	check(f.t, l.Close())
}

func TestDamagedLedger(t *testing.T) {
	f := ledgerFixture(t)
	pristine := read(t, f.db)
	for _, b := range [][]byte{[]byte("this is not a database"), pristine[:10]} {
		check(t, os.WriteFile(f.db, b, 0600))
		refusal(t, f.open(), ErrUnavailable)
		want(t, read(t, f.db), b)
	}
	check(t, os.WriteFile(f.db, pristine, 0600))
	check(t, os.Chmod(f.db, 0644))
	refusal(t, f.open(), remotestore.ErrUnsafeObjects)
	check(t, os.Chmod(f.db, 0600))
	outside := filepath.Join(f.root, "outside.db")
	check(t, os.Rename(f.db, outside))
	check(t, os.Symlink(outside, f.db))
	refusal(t, f.open(), remotestore.ErrUnsafeObjects)
	if !bytes.Equal(read(t, outside), pristine) {
		t.Fatal("outside ledger changed")
	}
	check(t, os.Remove(f.db))
	check(t, os.Rename(outside, f.db))
	f.damage("PRAGMA user_version=2")
	refusal(t, f.open(), ErrUnsupported)
	for _, stmt := range []string{"PRAGMA user_version=1; CREATE TABLE stray(x)", "DROP TABLE stray; DROP TRIGGER intents_retained",
		"CREATE TRIGGER intents_retained BEFORE DELETE ON intents BEGIN SELECT RAISE(ABORT,'retained original intent'); END; UPDATE intents SET next_index=9",
		"UPDATE intents SET next_index=1,payload_charged=0"} {
		f.damage(stmt)
		refusal(t, f.open(), ErrUnavailable)
	}
	f.damage("UPDATE intents SET payload_charged=4096")
	check(t, f.open())
}

func TestSidecars(t *testing.T) {
	f := ledgerFixture(t)
	outside := filepath.Join(f.root, "outside-journal")
	check(t, os.WriteFile(outside, []byte("outside"), 0600))
	journal := f.db + "-journal"
	check(t, os.Symlink(outside, journal))
	refusal(t, f.open(), remotestore.ErrUnsafeObjects)
	check(t, os.Remove(journal))
	for _, suffix := range []string{"-journal", "-wal", "-shm"} {
		path := f.db + suffix
		check(t, os.WriteFile(path, nil, 0600))
		if suffix == "-journal" {
			check(t, os.Chmod(path, 0644))
		}
		refusal(t, f.open(), remotestore.ErrUnsafeObjects)
		check(t, os.Remove(path))
	}
	want(t, string(read(t, outside)), "outside")
	check(t, f.open())
}

func TestImmutable(t *testing.T) {
	f := ledgerFixture(t)
	check(t, f.open())
	check(t, f.RemoveNamespace(f.ctx, id(1)))
	for _, stmt := range []string{"UPDATE intents SET payload_bytes=1", "UPDATE intents SET payload_sha256=zeroblob(32)", "UPDATE intents SET binding=x''", "UPDATE intents SET expires_ms=expires_ms+1", "UPDATE intents SET intent=zeroblob(32)", "DELETE FROM intents", "DELETE FROM namespaces"} {
		if _, err := f.inner.db.ExecContext(f.ctx, stmt); err == nil {
			t.Fatal(stmt)
		}
	}
	tr, err := f.Status(f.ctx, id(1))
	check(t, err)
	want(t, tr.State, Unavailable)
	want(t, tr.Original, spec(1, 1, 1, []byte("abc")))
}
