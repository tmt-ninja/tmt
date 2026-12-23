package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// An event capture that meets a capture in flight does not wait and does not
// observe; it answers "not published" with no error. The writer in flight then
// observes once more, so what the event changed is saved without another event
// (#8732: with many members starting at once, the last ones were never saved).
func TestWorkspaceEventContenderSkipsWithoutObservingAndTheWriterCapturesForIt(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	const socket = "/tmp/example/socket"
	at := func(captured uint64, name string) Snapshot {
		t.Helper()
		snapshot, err := DecodeSnapshot(snapshotFixture(t, socket, int(captured), 1))
		if err != nil {
			t.Fatal(err)
		}
		snapshot.Windows[0].Name = name
		return snapshot
	}
	latest := func() Snapshot {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(root.Dir, "workspace", digestHex([]byte(socket)), "latest.json"))
		if err != nil {
			t.Fatal(err)
		}
		snapshot, err := DecodeSnapshot(body)
		if err != nil {
			t.Fatal(err)
		}
		return snapshot
	}
	publish := func(observe func(context.Context) (Snapshot, error)) (bool, error) {
		return captureTmuxEvent(t.Context(), root, socket, nil, observe)
	}
	if published, err := publish(func(context.Context) (Snapshot, error) { return at(1, "first layout"), nil }); err != nil || !published {
		t.Fatalf("the first capture = %v, %v", published, err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	type result struct {
		published bool
		err       error
	}
	writer := make(chan result, 1)
	rounds := 0
	go func() {
		published, err := publish(func(context.Context) (Snapshot, error) {
			if rounds++; rounds > 1 {
				return at(3, "what the contender changed"), nil
			}
			close(entered)
			select {
			case <-release:
			case <-time.After(5 * time.Second):
			}
			return at(2, "second layout"), nil
		})
		writer <- result{published, err}
	}()
	select {
	case <-entered:
	case done := <-writer:
		t.Fatalf("the writer returned without observing: %v, %v", done.published, done.err)
	case <-time.After(5 * time.Second):
		t.Fatal("the writer did not reach its observation within 5 s")
	}
	observed := false
	published, err := publish(func(context.Context) (Snapshot, error) {
		observed = true
		return at(9, "contender"), nil
	})
	if published || err != nil || observed {
		t.Errorf("a contender = published %v, error %v, observed %v; want skipped with no error and no observation", published, err, observed)
	}
	if got := latest().CapturedAtMs; got != 1 {
		t.Errorf("while the writer holds the store the snapshot is of %d, want the first", got)
	}
	close(release)
	select {
	case done := <-writer:
		if done.err != nil || !done.published {
			t.Fatalf("the writer in flight = %v, %v", done.published, done.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the writer did not finish within 5 s")
	}
	if got := latest(); rounds != 2 || got.CapturedAtMs != 3 || got.Windows[0].Name != "what the contender changed" {
		t.Errorf("after %d rounds the snapshot = %d %q", rounds, got.CapturedAtMs, got.Windows[0].Name)
	}
}

// #8755: reading the settings, the lock and the previous snapshot from a slow
// disk used the observation's 200 ms, so an event returned without observing
// although no other capture was in flight. Only the observation has a budget.
func TestWorkspaceEventBudgetBoundsOnlyTheObservation(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	const socket = "/tmp/example/socket"
	key := digestHex([]byte(socket))
	if err := ensureWorkspaceStore(root, key); err != nil {
		t.Fatal(err)
	}
	if _, err := captureRounds(t.Context(), root, key, true, func(ctx context.Context, _ *publicationStore, _ bool) (bool, error) {
		if deadline, bounded := ctx.Deadline(); bounded {
			t.Errorf("reading the store must end within %s", time.Until(deadline))
		}
		return false, nil
	}); err != nil {
		t.Fatal(err)
	}
	published, err := captureTmuxEvent(t.Context(), root, socket, nil, func(ctx context.Context) (Snapshot, error) {
		if _, bounded := ctx.Deadline(); !bounded {
			t.Error("the observation has no budget")
		}
		return DecodeSnapshot(snapshotFixture(t, socket, 1, 1))
	})
	if err != nil || !published {
		t.Fatalf("capture = %v, %v", published, err)
	}
}

// On a busy host captures fail. A mark lets one hook try before its period; if
// that hook put the mark back, every hook of every agent would observe again.
func TestWorkspaceMissedMarkAllowsOneAttemptInsideThePeriod(t *testing.T) {
	process := core.ProcessIncarnation{PID: 42, StartIdentity: "ps-v1:Sat Jan 1 00:00:00 2000"}
	for name, admit := range map[string]func(*publicationStore, uint64, bool) (bool, error){
		"tmux": func(store *publicationStore, nowMs uint64, due bool) (bool, error) {
			return store.admitCapture(process, nowMs, due)
		},
		"built-in": func(store *publicationStore, nowMs uint64, due bool) (bool, error) {
			return store.admitPeriod(nowMs, due)
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
			key := digestHex([]byte("/tmp/example/socket"))
			if err := ensureWorkspaceStore(root, key); err != nil {
				t.Fatal(err)
			}
			busy := errors.New("the host did not answer in time")
			observed := 0
			hook := func(nowMs uint64, answer error) error {
				_, err := captureRounds(t.Context(), root, key, false, func(_ context.Context, store *publicationStore, due bool) (bool, error) {
					if admitted, err := admit(store, nowMs, due); err != nil || !admitted {
						return false, err
					}
					observed++
					return false, answer
				})
				return err
			}
			if err := hook(1000, nil); err != nil || observed != 1 {
				t.Fatalf("the period's own capture = %v after %d observations", err, observed)
			}
			if _, err := captureRounds(t.Context(), root, key, true, func(context.Context, *publicationStore, bool) (bool, error) {
				return false, busy
			}); !errors.Is(err, busy) {
				t.Fatalf("the event = %v, want its failure", err)
			}
			if err := hook(1001, busy); !errors.Is(err, busy) || observed != 2 {
				t.Fatalf("the hook after a failed event = %v after %d observations, want one try", err, observed)
			}
			if err := hook(1002, nil); err != nil || observed != 2 {
				t.Fatalf("a further hook inside the period = %v after %d observations, want none", err, observed)
			}
			if err := hook(1001+capturePeriodMs, nil); err != nil || observed != 3 {
				t.Fatalf("the hook after the period = %v after %d observations, want one more", err, observed)
			}
		})
	}
}
