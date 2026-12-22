package cli

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestHookPublicationUnavailableIsUnpublished(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	root := home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)}
	app := application{}
	publication, err := app.publishHookCapture(t.Context(), root, hookFlushTestEvent())
	if !errors.Is(err, storage.ErrHookQueueUnavailable) || publication.Status != core.HookPublicationUnpublished {
		t.Fatalf("missing queue publication = %+v, %v", publication, err)
	}
	if _, err := os.Lstat(root.Database); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("publication provisioned storage: %v", err)
	}
}

func TestHookPublicationPreservesRecordedAndUnknownWithoutSpawning(t *testing.T) {
	root, queue := hookFlushFixture(t)
	t.Setenv(home.EnvHome, root.Dir)
	app := application{hookFlusherExecutable: filepath.Join(root.Dir, "missing-executable")}
	ctx := t.Context()
	store, err := storage.OpenExistingCapture(ctx, root, 0)
	if err != nil || store == nil {
		t.Fatalf("open capture store = %v, %v", store, err)
	}
	event := hookFlushTestEvent()
	want, err := store.CommitCapture(ctx, event)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(root.Dir, "hook-writes.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(ctx, `CREATE TRIGGER refuse_capture_insert BEFORE INSERT ON hook_writes
		BEGIN SELECT RAISE(ABORT, 'private fixture refusal'); END`); err != nil {
		t.Fatal(err)
	}

	recorded, err := app.publishHookCapture(ctx, root, event)
	if err != nil || recorded.Status != core.HookPublicationRecorded || recorded.Receipt == nil ||
		recorded.Receipt.EventID != want.EventID || recorded.Receipt.Outcome != want.Outcome ||
		recorded.Receipt.CommittedAtMs != want.CommittedAtMs {
		t.Fatalf("recorded publication = %+v, %v", recorded, err)
	}
	// With both the insert refused and the Core receipt unobservable, an
	// identical retry would be unsafe. A missing Core DB is not a missing queue.
	if err := os.Rename(root.Database, root.Database+".fixture-backup"); err != nil {
		t.Fatal(err)
	}
	accepted, err := settlePreparedProviderCapture(ctx, hookFlushTestEvent(),
		func(ctx context.Context, event core.HookCaptureEvent) (core.HookPublication, error) {
			unknown, err := app.publishHookCapture(ctx, root, event)
			if err == nil || errors.Is(err, storage.ErrHookQueueUnavailable) || unknown.Status != core.HookPublicationUnknown {
				t.Fatalf("unknown publication = %+v, %v", unknown, err)
			}
			return unknown, err
		},
		func(context.Context, core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
			t.Fatal("an uncertain append selected direct capture")
			return core.HookCaptureReceipt{}, nil
		}, nil)
	if accepted || err == nil {
		t.Fatalf("uncertain append accepted = %t, %v", accepted, err)
	}
	if entry, err := queue.Next(ctx); err != nil || entry != nil {
		t.Fatalf("unexpected queued event = %+v, %v", entry, err)
	}
	if names, err := filepath.Glob(filepath.Join(root.Dir, "hook-flush-*.log")); err != nil || len(names) != 0 {
		t.Fatalf("non-queued result started a flusher: %v, %v", names, err)
	}
}

func TestHookPublicationKeepsAcceptedEventAfterSpawnFailure(t *testing.T) {
	root, queue := hookFlushFixture(t)
	t.Setenv(home.EnvHome, root.Dir)
	app := application{hookFlusherExecutable: filepath.Join(root.Dir, "missing-executable")}
	event := hookFlushTestEvent()
	publication, err := app.publishHookCapture(t.Context(), root, event)
	if err != nil || publication.Status != core.HookPublicationQueued {
		t.Fatalf("publication after failed spawn = %+v, %v", publication, err)
	}
	entry, err := queue.Next(t.Context())
	if err != nil || entry == nil || entry.Event.ID != event.ID || entry.Committed {
		t.Fatalf("stored row = %+v, %v", entry, err)
	}
	names, err := filepath.Glob(filepath.Join(root.Dir, "hook-flush-*.log"))
	if err != nil || len(names) != 1 {
		t.Fatalf("startup diagnostics = %v, %v", names, err)
	}
	info, err := os.Stat(names[0])
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		t.Fatalf("startup log permissions = %v, %v", info, err)
	}
	log, err := os.ReadFile(names[0])
	const diagnostic = "hook_flush_start=unconfirmed stage=spawn queue_publication=accepted error_kind=NotFound\n"
	if err != nil || string(log) != diagnostic {
		t.Fatalf("startup diagnostic = %q, %v", log, err)
	}
}

func TestHookPublicationStartsDeclaredWorkerAfterLeavingClaim(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	root, queue := hookFlushFixture(t)
	binary := filepath.Join(t.TempDir(), "tmt")
	if output, err := privateFixtureBuild(ctx, binary, "../../cmd/tmt").CombinedOutput(); err != nil {
		t.Fatalf("build private CLI: %v %s", err, output)
	}
	t.Setenv(home.EnvHome, root.Dir)
	app := application{hookFlusherExecutable: binary}
	event := hookFlushTestEvent()

	claim, acquired, err := queue.TryClaim(ctx)
	if err != nil || !acquired {
		t.Fatalf("held claim = %t, %v", acquired, err)
	}
	defer claim.Close()
	publication, err := app.publishHookCapture(ctx, root, event)
	if err != nil || publication.Status != core.HookPublicationQueued {
		t.Fatalf("contended publication = %+v, %v", publication, err)
	}
	if names, err := filepath.Glob(filepath.Join(root.Dir, "hook-flush-*.log")); err != nil || len(names) != 0 {
		t.Fatalf("publication started a contender: %v, %v", names, err)
	}
	if err := claim.Close(); err != nil {
		t.Fatal(err)
	}

	// Publish another exact event. The finite worker recovers the earlier row
	// before the newer one and deletes its own private log only on completion.
	publication, err = app.publishHookCapture(ctx, root, hookFlushTestEvent())
	if err != nil || publication.Status != core.HookPublicationQueued {
		t.Fatalf("uncontended publication = %+v, %v", publication, err)
	}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		next, err := queue.Next(ctx)
		if next != nil || err != nil {
			return false, err
		}
		names, err := filepath.Glob(filepath.Join(root.Dir, "hook-flush-*.log"))
		return len(names) == 0, err
	})
}

// The publishing hook gives up while the flusher has started but not yet
// answered. The flusher is left running, outside the hook's process group, and
// commits the row on its own once it gets going.
func TestHookPublicationLeavesALateFlusherToCommitTheRow(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	root, queue := hookFlushFixture(t)
	gate, held := heldHookFlusher(t, ctx)
	t.Setenv(home.EnvHome, root.Dir)
	app := application{hookFlusherExecutable: held}
	// The hook runs out of time once the flusher is known to be running.
	hook, expire := context.WithCancel(ctx)
	defer expire()
	var pid, group int
	go expireOnceStarted(ctx, gate, expire)
	publication, err := app.publishHookCapture(hook, root, hookFlushTestEvent())
	if err != nil || publication.Status != core.HookPublicationQueued {
		t.Fatalf("publication = %+v, %v", publication, err)
	}
	started, err := os.ReadFile(filepath.Join(gate, "started"))
	if _, scan := fmt.Sscan(string(started), &pid, &group); err != nil || scan != nil || pid != group {
		t.Fatalf("flusher pid and group = %q, %v", started, err)
	}
	logs, err := filepath.Glob(filepath.Join(root.Dir, "hook-flush-*.log"))
	if err != nil || len(logs) != 1 {
		t.Fatalf("flusher logs = %v, %v", logs, err)
	}
	if log, err := os.ReadFile(logs[0]); err != nil || !strings.HasPrefix(string(log), "hook_flush_start=unconfirmed stage=spawn") {
		t.Fatalf("flusher log = %q, %v", log, err)
	}
	releaseAndRequireCommittedOnce(t, ctx, root, queue, gate)
}

// A hook worker's parent ends the worker's whole process group at its own
// deadline. A flusher not yet ready is outside that group and still commits.
func TestHookFlusherOutlivesTheKillOfItsWorkersProcessGroup(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	root, queue := hookFlushFixture(t)
	gate, held := heldHookFlusher(t, ctx)
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	// The parent runs out once the flusher is known to be running.
	parent, expire := context.WithCancel(ctx)
	defer expire()
	go expireOnceStarted(ctx, gate, expire)
	res, err := clitest.RunSpec(parent, ports.ProcessSpec{Path: executable, Args: []string{"-test.run=^TestHookFlushGroupWorker$"},
		Env:     []string{"PATH=" + clitest.ToolPath, "HOME=" + gate, home.EnvHome + "=" + root.Dir, "TMT_TEST_HOOK_FLUSHER=" + held, "TMT_TEST_HOOK_ROOT=" + root.Dir},
		Timeout: 60 * time.Second, MaxOut: 64 << 10})
	if !errors.Is(err, context.Canceled) || ctx.Err() != nil {
		t.Fatalf("worker was not ended by its parent: %v %d %s %s", err, res.ExitCode, res.Stdout, res.Stderr)
	}
	releaseAndRequireCommittedOnce(t, ctx, root, queue, gate)
}

// The worker of the test above: it publishes, then stays until it is killed.
func TestHookFlushGroupWorker(t *testing.T) {
	flusher := os.Getenv("TMT_TEST_HOOK_FLUSHER")
	if flusher == "" {
		return
	}
	// The test binary pins its own state root at start; select the parent's.
	t.Setenv(home.EnvHome, os.Getenv("TMT_TEST_HOOK_ROOT"))
	userHome, err := processHome()
	if err != nil {
		t.Fatal(err)
	}
	root, err := home.Resolve(invoke.LookupEnv, userHome)
	if err != nil {
		t.Fatal(err)
	}
	app := application{hookFlusherExecutable: flusher}
	if _, err := app.publishHookCapture(t.Context(), root, hookFlushTestEvent()); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Minute)
}

// heldHookFlusher is the real CLI behind a gate: it records its pid and
// process group, then waits for the release file. The wait is bounded, and
// ends if the test's directory is gone.
func heldHookFlusher(t *testing.T, ctx context.Context) (gate, held string) {
	t.Helper()
	gate = t.TempDir()
	if output, err := privateFixtureBuild(ctx, filepath.Join(gate, "real"), "../../cmd/tmt").CombinedOutput(); err != nil {
		t.Fatalf("build private CLI: %v %s", err, output)
	}
	held = filepath.Join(gate, "tmt")
	script := "#!/bin/sh\nd=" + core.CommandWord(gate) + `
echo "$$ $(/bin/ps -o pgid= -p $$)" > "$d/starting" && /bin/mv "$d/starting" "$d/started"
i=0
while [ ! -e "$d/release" ]; do
	i=$((i+1)); [ -d "$d" ] && [ $i -lt 3000 ] || exit 1
	/bin/sleep 0.02
done
exec "$d/real" "$@"
`
	if err := clitest.LinkScript(held, script); err != nil {
		t.Fatal(err)
	}
	return gate, held
}

func expireOnceStarted(ctx context.Context, gate string, expire context.CancelFunc) {
	defer expire()
	for ctx.Err() == nil {
		if _, err := os.Stat(filepath.Join(gate, "started")); err == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// releaseAndRequireCommittedOnce lets the held flusher go. No other hook runs,
// so only it can drain the row; it then removes its own log.
func releaseAndRequireCommittedOnce(t *testing.T, ctx context.Context, root home.Root, queue *storage.HookQueue, gate string) {
	t.Helper()
	logs, err := filepath.Glob(filepath.Join(root.Dir, "hook-flush-*.log"))
	if err != nil || len(logs) != 1 {
		t.Fatalf("flusher logs = %v, %v", logs, err)
	}
	if next, err := queue.Next(ctx); err != nil || next == nil {
		t.Fatalf("row before release = %+v, %v", next, err)
	}
	if err := os.WriteFile(filepath.Join(gate, "release"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	waitForPrivateFake(t, ctx, func() (bool, error) {
		next, err := queue.Next(ctx)
		if next != nil || err != nil {
			return false, err
		}
		_, err = os.Lstat(logs[0])
		return errors.Is(err, os.ErrNotExist), nil
	})
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var receipts int
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM hook_capture_receipts").Scan(&receipts); err != nil || receipts != 1 {
		t.Fatalf("receipts = %d, %v", receipts, err)
	}
}

func TestHookDrainForDigestMarksOnlyItsIdentityWithoutAcknowledging(t *testing.T) {
	root, queue := hookFlushFixture(t)
	selected, other := hookFlushTestEvent(), hookFlushTestEvent()
	other.Capture.Identity = "62c9f515-3fd0-4902-8dfa-ae3a2418777a"
	enqueueHookFlushTestEvent(t, queue, selected)
	enqueueHookFlushTestEvent(t, queue, other)
	store, err := storage.OpenExistingCapture(t.Context(), root, 0)
	if err != nil || store == nil {
		t.Fatalf("open existing capture = %v, %v", store, err)
	}
	defer store.Close()

	app := application{}
	if err := app.drainHookCapturesForDigest(t.Context(), root, store, selected.Capture.Identity); err != nil {
		t.Fatal(err)
	}
	next, err := queue.Next(t.Context())
	if err != nil || next == nil || next.Event.ID != selected.ID || !next.Committed {
		t.Fatalf("selected row was not committed and retained: %+v, %v", next, err)
	}
	next, err = queue.NextUncommitted(t.Context(), nil)
	if err != nil || next == nil || next.Event.ID != other.ID || next.Committed {
		t.Fatalf("other identity lost pending row: %+v, %v", next, err)
	}
}

type hookDrainRecorder struct {
	ports.CaptureStore
	events []core.HookEventID
}

func (s *hookDrainRecorder) CommitCapture(_ context.Context, event core.HookCaptureEvent) (core.HookCaptureReceipt, error) {
	s.events = append(s.events, event.ID)
	return core.HookCaptureReceipt{EventID: event.ID}, nil
}

func TestHookDrainBeforeSnapshotCommitsOnlyNativePrefix(t *testing.T) {
	root, queue := hookFlushFixture(t)
	events := make([]core.HookEventID, 65)
	for index := range events {
		event := hookFlushTestEvent()
		events[index] = event.ID
		enqueueHookFlushTestEvent(t, queue, event)
	}
	store := &hookDrainRecorder{}
	app := application{}
	if err := app.drainHookCapturesBeforeSnapshot(t.Context(), root, store); !errors.Is(err, errHookCapturesRemain) {
		t.Fatalf("remaining work = %v", err)
	}
	if len(store.events) != 64 {
		t.Fatalf("committed prefix has %d events", len(store.events))
	}
	for index, id := range store.events {
		if id != events[index] {
			t.Fatalf("committed out of sequence at index %d", index)
		}
	}
	next, err := queue.NextUncommitted(t.Context(), nil)
	if err != nil || next == nil || next.Event.ID != events[64] {
		t.Fatalf("65th row left queued = %+v, %v", next, err)
	}
	first, err := queue.Next(t.Context())
	if err != nil || first == nil || first.Event.ID != events[0] || !first.Committed {
		t.Fatalf("first committed row was not retained: %+v, %v", first, err)
	}
}

func TestHookDrainDigestSpendsOnlyTimeBeforeCompletionReserve(t *testing.T) {
	root, queue := hookFlushFixture(t)
	event := hookFlushTestEvent()
	enqueueHookFlushTestEvent(t, queue, event)
	app := application{}
	store := &hookDrainRecorder{}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if err := app.drainHookCapturesForDigest(ctx, root, store, event.Capture.Identity); err == nil {
		t.Fatal("spent the completion reserve on a queued event")
	}
	entry, err := queue.NextUncommitted(t.Context(), nil)
	if len(store.events) != 0 || err != nil || entry == nil || entry.Event.ID != event.ID {
		t.Fatalf("expired drain consumed queue work: %+v, %v", entry, err)
	}
}
