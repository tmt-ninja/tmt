package workspace

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

func TestWorkspaceCaptureRecordedCoalescesFailuresAndFencesPublishedServer(t *testing.T) {
	// Keep filesystem and scheduler delays off the acquisition clock. The
	// coordination stamp still uses the explicit millisecond values below.
	synctest.Test(t, checkRecordedCapture)
}

func checkRecordedCapture(t *testing.T) {
	root, socket, store := namedFixture(t)
	before := snapshotFixture(t, socket, 1, 1)
	latest := filepath.Join(store, "latest.json")
	if err := os.WriteFile(latest, before, 0600); err != nil {
		t.Fatal(err)
	}
	previous, err := DecodeSnapshot(before)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	capture := func(ctx context.Context, server SnapshotServer) (Snapshot, error) {
		deadline, bounded := ctx.Deadline()
		if !bounded || time.Until(deadline) != 200*time.Millisecond || !sameSnapshotServer(server, previous.Server) {
			t.Fatalf("uncorrelated capture: %+v, deadline %t, remaining %v", server, bounded, time.Until(deadline))
		}
		count++
		switch count {
		case 1:
			return Snapshot{}, ErrCaptureServerNotCurrent
		case 2:
			moved := previous
			moved.Server.Process.PID++
			return moved, nil
		case 3:
			// Let the real context expire in virtual time. The same changed
			// topology must only publish on the final, timely observation.
			<-ctx.Done()
		case 4:
			return previous, nil
		}
		changed := previous
		changed.CapturedAtMs = 11
		changed.Windows = append([]SnapshotWindow(nil), previous.Windows...)
		changed.Windows[0].Name = "new topology"
		return changed, nil
	}
	for _, step := range []struct {
		now  uint64
		want CaptureReport
	}{
		{100, CaptureReport{Attempted: 1, Reasons: map[string]int{"server_not_current": 1}}},
		{101, CaptureReport{Skipped: 1, Reasons: map[string]int{"not_due": 1}}},
		{30_100, CaptureReport{Attempted: 1, Reasons: map[string]int{"server_changed": 1}}},
		{60_100, CaptureReport{Attempted: 1, Reasons: map[string]int{"deadline": 1}}},
		{60_101, CaptureReport{Skipped: 1, Reasons: map[string]int{"not_due": 1}}},
		{1, CaptureReport{Attempted: 1, Reasons: map[string]int{"unchanged": 1}}},
		{30_001, CaptureReport{Attempted: 1, Published: 1}},
	} {
		got, err := CaptureRecorded(t.Context(), root, step.now, capture)
		if err != nil || !reflect.DeepEqual(got, step.want) {
			t.Fatalf("time %d: capture report = %+v, %v; want %+v", step.now, got, err, step.want)
		}
		if step.want.Published == 0 {
			if data, err := os.ReadFile(latest); err != nil || !bytes.Equal(data, before) {
				t.Fatalf("time %d: refused capture changed previous bytes: %v", step.now, err)
			}
		}
	}
	published, err := Acquire(root, socket, "", "")
	if err != nil || published.Snapshot.CapturedAtMs != 11 || len(published.Snapshot.Windows) != 1 || published.Snapshot.Windows[0].Name != "new topology" {
		t.Fatalf("latest capture = %+v, %v", published.Snapshot, err)
	}
}

func TestWorkspaceCaptureRecordedRefusesLockAndMalformedStamp(t *testing.T) {
	root, socket, store := namedFixture(t)
	result, err := CaptureRecorded(t.Context(), home.Root{Dir: filepath.Join(root.Dir, "absent")}, 0, nil)
	if err != nil || result.Reasons != nil || result.Attempted != 0 || result.Published != 0 || result.Skipped != 0 {
		t.Fatalf("absent recorded tree = %+v, %v", result, err)
	}
	if err := os.WriteFile(filepath.Join(store, "latest.json"), snapshotFixture(t, socket, 1, 1), 0600); err != nil {
		t.Fatal(err)
	}
	dir, err := openSocketStore(root, socket)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	lock, err := sys.OpenEntryNoFollow(dir, "publication.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := sys.TryLockExclusive(lock); err != nil || !ok {
		lock.Close()
		t.Fatalf("private lock: %t, %v", ok, err)
	}
	got, err := CaptureRecorded(t.Context(), root, 0, nil)
	if closeErr := lock.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil || got.Reasons["busy"] != 1 || got.Skipped != 1 || got.Attempted != 0 {
		t.Fatalf("lock refusal = %+v, %v", got, err)
	}
	stamp := filepath.Join(store, captureAttemptFile)
	malformed := []byte(`{"version":1,"pid":10,"start":"native-start"}`)
	if err := os.WriteFile(stamp, malformed, 0600); err != nil {
		t.Fatal(err)
	}
	got, err = CaptureRecorded(t.Context(), root, 0, nil)
	if err != nil || got.Reasons["refused"] != 1 || got.Skipped != 1 || got.Attempted != 0 {
		t.Fatalf("malformed stamp = %+v, %v", got, err)
	}
	if read, err := os.ReadFile(stamp); err != nil || !bytes.Equal(read, malformed) {
		t.Fatalf("malformed stamp replaced: %v", err)
	}
}

func TestWorkspaceCommandRefreshUsesStrictNativeInterval(t *testing.T) {
	root, candidate, _ := namedFixture(t)
	root.Config = filepath.Join(root.Dir, "config.json")
	snapshot, err := DecodeSnapshot(snapshotFixture(t, candidate, 60_011, 2))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, config string
		now          uint64
		previous     bool
		due          bool
	}{
		{"first", "{}", 1, false, true},
		{"before", "{}", 60_009, true, false},
		{"equal", "{}", 60_010, true, false},
		{"due", "{}", 60_011, true, true},
		{"rollback", "{}", 9, true, false},
		{"event only", "{\"workspace\":{\"snapshotIntervalMs\":0}}", 60_011, false, false},
		{"disabled", "{\"workspace\":{\"snapshotEnabled\":false}}", 60_011, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(root.Config, []byte(tc.config), 0600); err != nil {
				t.Fatal(err)
			}
			// Use an independent store for each interval decision.
			socket := candidate + "-" + tc.name
			key := digestHex([]byte(socket))
			if err := ensureWorkspaceStore(root, key); err != nil {
				t.Fatal(err)
			}
			latest := filepath.Join(root.Dir, "workspace", key, "latest.json")
			prior := snapshotFixture(t, socket, 10, 1)
			if tc.previous {
				if err := os.WriteFile(latest, prior, 0600); err != nil {
					t.Fatal(err)
				}
			}
			seen := false
			published, err := captureTmuxEvent(t.Context(), root, socket, &tc.now, func(context.Context) (Snapshot, error) {
				seen = true
				next := snapshot
				next.Server.Socket = socket
				return next, nil
			})
			if err != nil || seen != tc.due || published != tc.due {
				t.Fatalf("refresh: observed=%v published=%v err=%v, due=%v", seen, published, err, tc.due)
			}
			if !tc.due && tc.previous {
				if got, err := os.ReadFile(latest); err != nil || !bytes.Equal(got, prior) {
					t.Fatalf("skipped refresh changed snapshot: %v", err)
				}
			}
		})
	}
}

// Native publish_refresh (workspace.rs :426-445) and publish_gated
// (:538-557) take the lock, read the previous document and answer "not
// due" before any deadline is consulted; the deadline bounds only the
// capture. So a refresh that is not due answers false, not an error, even
// when its budget is already spent, and a due one still refuses to observe.
func TestWorkspaceRefreshDecidesDueBeforeItsDeadline(t *testing.T) {
	root, candidate, _ := namedFixture(t)
	root.Config = filepath.Join(root.Dir, "config.json")
	if err := os.WriteFile(root.Config, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	spent, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		name string
		now  uint64
		due  bool
	}{
		{"not due", 60_009, false},
		{"due", 60_011, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			socket := candidate + "-" + tc.name
			key := digestHex([]byte(socket))
			if err := ensureWorkspaceStore(root, key); err != nil {
				t.Fatal(err)
			}
			latest := filepath.Join(root.Dir, "workspace", key, "latest.json")
			prior := snapshotFixture(t, socket, 10, 1)
			if err := os.WriteFile(latest, prior, 0600); err != nil {
				t.Fatal(err)
			}
			seen := false
			published, err := captureTmuxEvent(spent, root, socket, &tc.now, func(context.Context) (Snapshot, error) {
				seen = true
				return Snapshot{}, errors.New("observed after the deadline")
			})
			if seen || published {
				t.Fatalf("spent budget: observed=%v published=%v", seen, published)
			}
			if tc.due != (err != nil) || tc.due && !errors.Is(err, context.Canceled) {
				t.Fatalf("spent budget, due=%v: err=%v", tc.due, err)
			}
			if got, err := os.ReadFile(latest); err != nil || !bytes.Equal(got, prior) {
				t.Fatalf("spent budget changed the snapshot: %v", err)
			}
		})
	}
}

// Native adapters/src/workspace/tests.rs:443
// command_contender_skips_and_observes_the_committed_timestamp_next_time: a
// refresh that meets another refresh inside its capture skips without
// capturing, and the next one sees the committed timestamp and skips too.
func TestWorkspaceCommandRefreshContenderSkipsAndThenSeesTheCommittedTimestamp(t *testing.T) {
	root, socket, _ := namedFixture(t)
	root.Config = filepath.Join(root.Dir, "config.json")
	if err := os.WriteFile(root.Config, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	snapshot, err := DecodeSnapshot(snapshotFixture(t, socket, 100_000, 2))
	if err != nil {
		t.Fatal(err)
	}
	now := uint64(100_000)
	entered, release := make(chan struct{}), make(chan struct{})
	type outcome struct {
		published bool
		err       error
	}
	writer := make(chan outcome, 1)
	go func() {
		at := now
		published, err := captureTmuxEvent(t.Context(), root, socket, &at, func(ctx context.Context) (Snapshot, error) {
			close(entered)
			select {
			case <-release:
				return snapshot, nil
			case <-ctx.Done():
				return Snapshot{}, ctx.Err()
			}
		})
		writer <- outcome{published, err}
	}()
	select {
	case <-entered:
	case result := <-writer:
		t.Fatalf("the writer ended before its capture: %+v", result)
	case <-time.After(5 * time.Second):
		t.Fatal("the writer never reached its capture")
	}
	refused := func(context.Context) (Snapshot, error) {
		t.Error("a refresh that should skip captured")
		return Snapshot{}, errors.New("unexpected capture")
	}
	at := now
	if published, err := captureTmuxEvent(t.Context(), root, socket, &at, refused); published || err != nil {
		t.Fatalf("contender during a capture: published=%v err=%v", published, err)
	}
	close(release)
	if result := <-writer; !result.published || result.err != nil {
		t.Fatalf("writer: %+v", result)
	}
	at = now
	if published, err := captureTmuxEvent(t.Context(), root, socket, &at, refused); published || err != nil {
		t.Fatalf("refresh at the committed timestamp: published=%v err=%v", published, err)
	}
}

// The older release saved a moment ago, so an ordinary capture would not be
// due. The save after an upgrade is taken anyway, and names a host it missed.
func TestCaptureAfterUpgradeSavesAtOnceAndNamesWhatItMissed(t *testing.T) {
	root, socket, store := namedFixture(t)
	if got := CaptureAfterUpgrade(t.Context(), home.Root{Dir: filepath.Join(root.Dir, "absent")}, 0, nil, nil); got != nil {
		t.Fatalf("without a saved workspace = %q", got)
	}
	body := snapshotFixture(t, socket, 1, 1)
	if err := os.WriteFile(filepath.Join(store, "latest.json"), body, 0600); err != nil {
		t.Fatal(err)
	}
	previous, err := DecodeSnapshot(body)
	if err != nil {
		t.Fatal(err)
	}
	var failure error
	capture := func(context.Context, SnapshotServer) (Snapshot, error) {
		changed := previous
		changed.CapturedAtMs = 11
		changed.Windows = append([]SnapshotWindow(nil), previous.Windows...)
		changed.Windows[0].Name = "after the upgrade"
		return changed, failure
	}
	if _, err := CaptureRecorded(t.Context(), root, 100, func(context.Context, SnapshotServer) (Snapshot, error) { return previous, nil }); err != nil {
		t.Fatal(err)
	}
	for _, step := range []struct {
		failure error
		want    []string
	}{{errors.New("tmux did not answer"), []string{"tmux " + socket}}, {ErrCaptureServerNotCurrent, nil}, {nil, nil}} {
		failure = step.failure
		if got := CaptureAfterUpgrade(t.Context(), root, 101, capture, nil); !slices.Equal(got, step.want) {
			t.Fatalf("after %v: not saved = %q, want %q", step.failure, got, step.want)
		}
	}
	saved, err := Acquire(root, socket, "", "")
	if err != nil || saved.Snapshot.Windows[0].Name != "after the upgrade" {
		t.Fatalf("saved = %+v, %v", saved.Snapshot, err)
	}
}
