package extstate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The trusted root may be an alias. Nothing beneath it may redirect a store.
func TestLayoutLookupAndPrivateNames(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "state")
	files := []string{"ops.db"}
	if l, err := ExistingLayout(root, "ops", files); err != nil || l != nil {
		t.Fatal(l, err)
	}
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("lookup created root", err)
	}
	if _, err := OpenLayout("relative", "ops", files); !errors.Is(err, errRootNotAbsolute) {
		t.Fatal(err)
	}
	for _, name := range []string{"", ".", "..", "a/b", "/abs"} {
		if _, err := OpenLayout(root, name, files); !errors.Is(err, errInvalidFileName) {
			t.Fatal(name, err)
		}
		if _, err := OpenLayout(root, "ops", []string{name}); !errors.Is(err, errInvalidFileName) {
			t.Fatal(name, err)
		}
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(base, "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Fatal(err)
	}
	l, err := OpenLayout(alias, "ops", files)
	if err != nil {
		t.Fatal(err)
	}
	existing, err := ExistingLayout(root, "ops", files)
	if err != nil || existing == nil || existing.Directory != l.Directory {
		t.Fatal(existing, err)
	}
	if _, err = l.createFile("other"); !errors.Is(err, errInvalidFileName) {
		t.Fatal(err)
	}
	if err = os.Symlink(l.Directory, filepath.Join(root, "redirect")); err != nil {
		t.Fatal(err)
	}
	for _, lookup := range []func(string, string, []string) (*Layout, error){OpenLayout, ExistingLayout} {
		if _, err = lookup(root, "redirect", files); !errors.Is(err, errUnsafeDirectory) {
			t.Fatal(err)
		}
	}
}

func TestDatabaseAndSidecarsRefuseUnsafeEntriesWithoutRepair(t *testing.T) {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		for _, kind := range []string{"mode", "directory", "link"} {
			t.Run("db"+suffix+"/"+kind, func(t *testing.T) {
				root := t.TempDir()
				l, err := OpenLayout(root, "ops", []string{"ops.db"})
				if err != nil {
					t.Fatal(err)
				}
				name := filepath.Join(l.Directory, "ops.db"+suffix)
				other := filepath.Join(root, "neighbor")
				if err = os.WriteFile(other, []byte("untouched"), 0600); err != nil {
					t.Fatal(err)
				}
				switch kind {
				case "mode":
					if err = os.WriteFile(name, nil, 0600); err == nil {
						err = os.Chmod(name, 0644)
					}
				case "directory":
					err = os.Mkdir(name, 0700)
				case "link":
					err = os.Symlink(other, name)
				}
				if err != nil {
					t.Fatal(err)
				}
				before, err := os.Lstat(name)
				if err != nil {
					t.Fatal(err)
				}
				var failure *Error
				store, err := openTestStore(t, root, testMigrations)
				if store != nil {
					store.Close()
					t.Fatal("unsafe entry admitted")
				}
				if !errors.As(err, &failure) || failure.Path != name {
					t.Fatalf("wrong refusal %v", err)
				}
				after, err := os.Lstat(name)
				if err != nil || !os.SameFile(before, after) || before.Mode() != after.Mode() {
					t.Fatal("entry repaired", err)
				}
				if data, err := os.ReadFile(other); err != nil || string(data) != "untouched" {
					t.Fatal(string(data), err)
				}
			})
		}
	}
}

func TestFailedMigrationAndDeferredCommitLeaveNoPartialState(t *testing.T) {
	root := t.TempDir()
	ctx := t.Context()
	broken := []Migration{testMigrations[0], {"bad", "CREATE TABLE residue(x); INSERT INTO missing VALUES(1);"}}
	if s, err := openTestStore(t, root, broken); err == nil {
		s.Close()
		t.Fatal("accepted invalid migration")
	} else if !strings.Contains(err.Error(), "missing") {
		t.Fatal(err)
	}
	s, err := openTestStore(t, root, testMigrations)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var n int
	if err = s.conn.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema WHERE name='residue'").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	if _, err = s.conn.ExecContext(ctx, "CREATE TABLE refs(id INTEGER REFERENCES notes(id) DEFERRABLE INITIALLY DEFERRED)"); err != nil {
		t.Fatal(err)
	}
	calls := 0
	err = s.Write(ctx, func(tx *Tx) error {
		calls++
		_, err := tx.ExecContext(ctx, "INSERT INTO refs VALUES(1)")
		return err
	})
	var failure *Error
	if calls != 1 || !errors.As(err, &failure) || failure.Operation != "commit write" || failure.MayNotBeSaved() || !strings.Contains(err.Error(), "FOREIGN KEY") {
		t.Fatal(calls, err)
	}
	if err = s.Write(ctx, func(tx *Tx) error { _, err := tx.ExecContext(ctx, "INSERT INTO notes VALUES(1,'ok')"); return err }); err != nil {
		t.Fatal(err)
	}
	if err = s.conn.QueryRowContext(ctx, "SELECT count(*) FROM refs").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestReadRestoresPolicyAndResetsBusyWait(t *testing.T) {
	s, err := openTestStore(t, t.TempDir(), testMigrations)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := t.Context()
	if err = s.Write(ctx, func(*Tx) error { return nil }); err != nil {
		t.Fatal(err)
	}
	for _, original := range []bool{false, true} {
		if original {
			if _, err = s.conn.ExecContext(ctx, "PRAGMA query_only=ON"); err != nil {
				t.Fatal(err)
			}
		}
		for _, want := range []error{nil, errors.New("declined")} {
			var wait int64
			var active, restored bool
			err = s.Read(ctx, func(tx *Tx) error {
				if e := tx.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&wait); e != nil {
					return e
				}
				if e := tx.QueryRowContext(ctx, "PRAGMA query_only").Scan(&active); e != nil {
					return e
				}
				return want
			})
			if err != want || wait != WriteWait.Milliseconds() || !active {
				t.Fatal(wait, active, err)
			}
			if err = s.conn.QueryRowContext(ctx, "PRAGMA query_only").Scan(&restored); err != nil || restored != original {
				t.Fatal(restored, err)
			}
		}
	}
}

func TestDocumentReservedAliasesAndBounds(t *testing.T) {
	dir, d := fixture(t)
	for _, name := range []string{".ops.toml.tmt-staging", ".OPS.TOML.TMT-Staging"} {
		if _, err := New(dir, filepath.Join(dir, name), 64, "retry"); err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Fatal(name, err)
		}
	}
	exact := strings.Repeat("x", 64)
	if err := d.Update(t.Context(), replace(exact)); err != nil {
		t.Fatal(err)
	}
	if err := d.Update(t.Context(), replace(exact+"x")); err == nil {
		t.Fatal("published oversized document")
	}
	if got, err := d.Read(); err != nil || string(got) != exact {
		t.Fatal(string(got), err)
	}
}

func TestBusyAtCommitIsUncertainOnlyAfterAdmission(t *testing.T) {
	root := t.TempDir()
	first, err := openTestStore(t, root, testMigrations)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	second, err := openTestStore(t, root, testMigrations)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	ctx := t.Context()
	if err := second.setBusy(ctx, 0, "probe"); err != nil {
		t.Fatal(err)
	}
	// Use an actual SQLite BUSY result. The same code has different
	// consequences before the callback and after the commit attempt.
	err = first.Write(ctx, func(*Tx) error {
		_, cause := second.conn.ExecContext(ctx, "BEGIN IMMEDIATE")
		if !busy(cause) {
			t.Fatalf("missing writer contention: %v", cause)
		}
		for _, commit := range []bool{false, true} {
			failure := lockError(second.path, second.retry, "write", commit, cause)
			if !failure.Timeout || failure.MayNotBeSaved() != commit || failure.Retry != "Run the same command again." || !errors.Is(failure, cause) {
				t.Fatal(commit, failure)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
