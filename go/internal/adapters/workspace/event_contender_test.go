package workspace

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native adapters/src/workspace/tests.rs:321
// concurrent_event_coalesces_without_waiting_and_last_successful_writer_wins:
// an event capture that meets a capture in flight does not wait and does not
// observe; it answers "not published" with no error and the stored snapshot
// stays the earlier one until the writer in flight commits. A caller that
// needs its own observation stored cannot rely on an event capture alone.
func TestWorkspaceEventContenderSkipsWithoutObservingAndTheLastWriterWins(t *testing.T) {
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
	go func() {
		published, err := publish(func(context.Context) (Snapshot, error) {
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
	if got := latest().CapturedAtMs; got != 2 {
		t.Errorf("after the writer the snapshot is of %d, want the second", got)
	}
	if published, err := publish(func(context.Context) (Snapshot, error) { return at(3, "third layout"), nil }); err != nil || !published {
		t.Fatalf("the last capture = %v, %v", published, err)
	}
	if got := latest(); got.CapturedAtMs != 3 || got.Windows[0].Name != "third layout" {
		t.Errorf("the last writer's snapshot = %d %q", got.CapturedAtMs, got.Windows[0].Name)
	}
}
