package storage

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

func TestMain(m *testing.M) {
	os.Exit(clitest.RunGuarded(m, os.Getenv("TMT_TEST_TRIAL_CHILD") != "" || os.Getenv("TMT_TEST_IMPORT_WRITER") != ""))
}

func trialFixture(t *testing.T, queue bool) home.Root {
	t.Helper()
	root := testRoot(t)
	if queue {
		// Ordinary setup represents a native-created current root, including
		// its separately initialized queue. Trial is enabled only afterward.
		normal, err := Open(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		if err := normal.Close(); err != nil {
			t.Fatal(err)
		}
	} else {
		seedCurrentStorage(t, root)
	}
	root.TrialNative = true
	return root
}

func trialBackupPath(path string) string { return path + ".pre-go-" + trialDay() + ".sqlite" }

func openTrialFixture(t *testing.T, root home.Root) *Storage {
	t.Helper()
	store, err := Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store
}

func trialIdentity(id string) core.Identity {
	return core.Identity{ID: core.IdentityID(id), Name: core.Name(id), CanonicalName: id, Lifetime: core.LifetimeSaved}
}

func TestTrialOpenRequiresExactNativeSchemaWithoutProvisioning(t *testing.T) {
	parallelStorageFixture(t)
	missing := testRoot(t)
	missing.TrialNative = true
	if store, err := Open(t.Context(), missing); store != nil || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing trial root: %v, %v", store, err)
	}
	if _, err := os.Stat(missing.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing trial open created root: %v", err)
	}
	for _, tc := range []struct {
		name, mutation, want string
	}{
		{"current", "", ""},
		{"past", "DROP TABLE digest_rule_events; DROP TABLE digest_rule_revisions; DROP TABLE digest_priorities; DELETE FROM _migrations WHERE version=104", "requires schema version 104, found 103"},
		{"future", "INSERT INTO _migrations(version,name,applied_at) SELECT 105,'future',applied_at FROM _migrations WHERE version=104", "database schema version 105 is newer than supported version 104"},
		{"malformed", "UPDATE _migrations SET name='wrong' WHERE version=104", "wrong"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := trialFixture(t, false)
			if tc.mutation != "" {
				db := openFootprintFixture(t, root.Database)
				_, err := db.ExecContext(t.Context(), tc.mutation)
				if err := errors.Join(err, db.Close()); err != nil {
					t.Fatal(err)
				}
			}
			before, err := os.ReadFile(root.Database)
			if err != nil {
				t.Fatal(err)
			}
			store, err := Open(t.Context(), root)
			if tc.want == "" {
				if err != nil || store == nil {
					t.Fatalf("current trial open: %v, %v", store, err)
				}
				if version, err := store.SchemaVersion(t.Context()); err != nil || version != uint64(SchemaVersion) {
					t.Fatalf("trial schema: %d, %v", version, err)
				}
				if err := store.Close(); err != nil {
					t.Fatal(err)
				}
			} else if store != nil || err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("trial schema %s: %v, %v", tc.name, store, err)
			}
			after, err := os.ReadFile(root.Database)
			if err != nil || !bytes.Equal(before, after) {
				t.Fatalf("trial open changed persistent database: %v", err)
			}
			for _, path := range []string{trialBackupPath(root.Database), filepath.Join(root.Dir, hookQueueFilename)} {
				if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("trial read or refusal provisioned %s: %v", filepath.Base(path), err)
				}
			}
		})
	}
}

func TestTrialOnlineBackupIncludesWALAndPrecedesImmediateWriter(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	root := trialFixture(t, false)
	normal, err := openSQLite(root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer normal.Close()
	// A different connection puts this committed identity in WAL.
	if _, err := normal.ExecContext(ctx, `INSERT INTO identities(id,name,canonical_name,lifetime,created_at,updated_at)
		VALUES('wal-only','wal-only','wal-only','saved','1000','1000')`); err != nil {
		t.Fatal(err)
	}
	source, err := os.ReadFile(root.Database)
	if err != nil || bytes.Contains(source, []byte("wal-only")) {
		t.Fatalf("fixture is not WAL-only: %v", err)
	}
	walBefore, err := os.ReadFile(root.Database + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	reader := openTrialFixture(t, root)
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	walAfter, err := os.ReadFile(root.Database + "-wal")
	if err != nil || !bytes.Equal(walBefore, walAfter) {
		t.Fatalf("trial read-only close changed WAL: %v", err)
	}

	store := openTrialFixture(t, root)
	var wait uint64
	if err := store.db.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&wait); err != nil || wait != 5000 {
		t.Fatalf("native Core busy timeout = %d, %v", wait, err)
	}
	competitor, err := normal.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer competitor.Close()
	if err := setBusyTimeout(ctx, competitor, 0); err != nil {
		t.Fatal(err)
	}
	if err := store.Write(ctx, func(tx ports.StoreTx) error {
		// BEGIN IMMEDIATE acquired the writer before the callback does any SQL.
		other, err := competitor.BeginTx(ctx, nil)
		if other != nil {
			_ = other.Rollback()
		}
		if !isBusy(err) {
			t.Fatalf("competing writer was not refused before trial mutation: %v", err)
		}
		return tx.Identities().Insert(trialIdentity("first-write"), 2000)
	}); err != nil {
		t.Fatal(err)
	}
	assertTrialBackupIdentities(t, root.Database, "wal-only")

	holder, err := competitor.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Rollback()
	if err := store.Read(ctx, func(tx ports.StoreTx) error {
		got, err := tx.Identities().FindByID("first-write")
		if err != nil || got == nil {
			t.Fatalf("deferred trial read while writer held: %+v, %v", got, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func assertTrialBackupIdentities(t *testing.T, source, names string) {
	t.Helper()
	path := trialBackupPath(source)
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("private backup file: %v, %v", info, err)
	}
	db := openFootprintFixture(t, path)
	defer db.Close()
	var mode string
	if err := db.QueryRowContext(t.Context(), "PRAGMA journal_mode").Scan(&mode); err != nil || mode != "delete" {
		t.Fatalf("standalone backup journal mode = %q, %v", mode, err)
	}
	var got string
	if err := db.QueryRowContext(t.Context(), "SELECT COALESCE(group_concat(id,','),'') FROM (SELECT id FROM identities ORDER BY id)").Scan(&got); err != nil || got != names {
		t.Fatalf("backup rows = %q, %v, want %q", got, err, names)
	}
}

func TestTrialFailedBackupRefusesEveryCoreWriter(t *testing.T) {
	parallelStorageFixture(t)
	ctx := t.Context()
	root := trialFixture(t, true)
	path := trialBackupPath(root.Database)
	// A pre-existing invalid publication can never be replaced or accepted.
	if err := os.WriteFile(path, []byte("invalid backup"), 0600); err != nil {
		t.Fatal(err)
	}
	store := openTrialFixture(t, root)
	if err := store.Write(ctx, func(ports.StoreTx) error {
		t.Fatal("failed trial backup reached the writer callback")
		return nil
	}); err == nil {
		t.Fatal("trial write accepted invalid backup")
	}

	hook, err := OpenExistingCapture(ctx, root, 0)
	if err != nil || hook == nil {
		t.Fatalf("trial hook open: %v, %v", hook, err)
	}
	defer hook.Close()
	flusher, err := OpenHookFlusher(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	defer flusher.Close()
	event := hookDiagnostic(hookID1, bindingOwnerID)
	if _, err := flusher.CommitCapture(ctx, event); err == nil {
		t.Fatal("trial flusher accepted invalid backup")
	}
	deadline, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if _, err := hook.CommitCaptureWithin(deadline, event); err == nil {
		t.Fatal("bounded trial hook accepted invalid backup")
	}
	var receipts int
	if err := store.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM hook_capture_receipts").Scan(&receipts); err != nil || receipts != 0 {
		t.Fatalf("failed backup wrote %d receipts, %v", receipts, err)
	}
	published, err := os.ReadFile(path)
	if err != nil || string(published) != "invalid backup" {
		t.Fatalf("invalid daily file was replaced: %q, %v", published, err)
	}
}

func TestTrialHookQueueGetsItsOwnPrewriteBackup(t *testing.T) {
	parallelStorageFixture(t)
	root := trialFixture(t, true)
	ctx := t.Context()
	path := filepath.Join(root.Dir, hookQueueFilename)
	plain := root
	plain.TrialNative = false
	original, err := OpenHookQueue(ctx, plain, 0)
	if err != nil {
		t.Fatal(err)
	}
	first := hookDiagnostic(hookID1, bindingOwnerID)
	if _, err := original.Enqueue(ctx, first); err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	queue, err := OpenHookQueue(ctx, root, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer queue.Close()
	// This direct mutation used to bypass the shared queue writer.
	if err := queue.MarkCommitted(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	backup := openFootprintFixture(t, trialBackupPath(path))
	defer backup.Close()
	var committed bool
	if err := backup.QueryRowContext(ctx, "SELECT committed FROM hook_writes WHERE event_id=?", first.ID).Scan(&committed); err != nil || committed {
		t.Fatalf("queue backup missed the original uncommitted event: %t, %v", committed, err)
	}
	if err := queue.Acknowledge(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if err := backup.QueryRowContext(ctx, "SELECT committed FROM hook_writes WHERE event_id=?", first.ID).Scan(&committed); err != nil || committed {
		t.Fatalf("daily queue snapshot changed after acknowledge: %t, %v", committed, err)
	}
	if _, err := os.Stat(trialBackupPath(root.Database)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("queue-only write produced Core backup: %v", err)
	}
}

func TestTrialDailyBackupAcrossIndependentProcesses(t *testing.T) {
	root := trialFixture(t, false)
	lock, err := openHookLock(root.Database + ".pre-go.lock")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lock.Close() })
	if acquired, err := sys.TryLockExclusive(lock); err != nil || !acquired {
		t.Fatalf("test backup lock: %t, %v", acquired, err)
	}
	run := func(mode string) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestTrialBackupChild$")
		cmd.Env = append(tmuxtest.GuardEnv(), "TMPDIR="+os.TempDir(), "TMT_TEST_TRIAL_CHILD="+mode, "TMT_TEST_TRIAL_ROOT="+root.Dir,
			"HOME="+t.TempDir(), home.EnvHome+"="+root.Dir)
		if out, err := clitest.CombinedOutput(cmd); err != nil {
			t.Fatalf("trial child %s: %v\n%s", mode, err, out)
		}
	}
	run("blocked")
	if _, err := os.Stat(trialBackupPath(root.Database)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("contending process made daily file: %v", err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	run("first-process")
	path := trialBackupPath(root.Database)
	first, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	run("second-process")
	second, err := os.Stat(path)
	if err != nil || !os.SameFile(first, second) {
		t.Fatalf("a second process replaced the daily backup: %v", err)
	}
	assertTrialBackupIdentities(t, root.Database, "")
}

func TestTrialBackupChild(t *testing.T) {
	mode := os.Getenv("TMT_TEST_TRIAL_CHILD")
	if mode == "" {
		return
	}
	dir := os.Getenv("TMT_TEST_TRIAL_ROOT")
	if dir != os.Getenv(home.EnvHome) {
		t.Fatal("trial test child root differs from its guarded Core root")
	}
	clitest.RequireEnvironment(t, os.Environ())
	root := home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName), TrialNative: true}
	store := openTrialFixture(t, root)
	var called bool
	err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		called = true
		return tx.Identities().Insert(trialIdentity(mode), 2000)
	})
	if mode == "blocked" {
		var busy *BusyError
		if called || !errors.As(err, &busy) {
			t.Fatalf("trial lock contention: called=%t, %v", called, err)
		}
	} else if !called || err != nil {
		t.Fatalf("trial child writer: called=%t, %v", called, err)
	}
}
