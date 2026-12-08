package workspace

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native adapters/src/workspace/tests.rs:285
// disabled_capture_performs_no_host_work_and_preserves_opaque_config, its
// capture half: a home that disables capture from the start gets no host
// observation and no store, and once enabled an interval of zero does not
// stop an event capture. The config half is internal/cli
// TestConfigSetKeepsOpaqueMembersAndTheOtherWorkspaceSetting.
func TestWorkspaceDisabledFromTheStartObservesNothingAndCreatesNoStore(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	const socket = "/tmp/example/socket"
	write := func(config string) {
		t.Helper()
		if err := os.WriteFile(root.Config, []byte(config), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(`{"custom":{"kept":7},"workspace":{"snapshotEnabled":false,"snapshotIntervalMs":0}}`)
	observed := false
	published, err := captureTmuxEvent(t.Context(), root, socket, nil, func(context.Context) (Snapshot, error) {
		observed = true
		return Snapshot{}, errors.New("disabled capture")
	})
	if published || err != nil || observed {
		t.Fatalf("a disabled event = published %v, %v, observed %v", published, err, observed)
	}
	if _, err := os.Lstat(filepath.Join(root.Dir, "workspace")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a disabled capture left a store: %v", err)
	}
	write(`{"custom":{"kept":7},"workspace":{"snapshotEnabled":true,"snapshotIntervalMs":0}}`)
	snapshot, err := DecodeSnapshot(snapshotFixture(t, socket, 1, 1))
	if err != nil {
		t.Fatal(err)
	}
	if published, err := captureTmuxEvent(t.Context(), root, socket, nil, func(context.Context) (Snapshot, error) { return snapshot, nil }); err != nil || !published {
		t.Fatalf("an event at interval zero = %v, %v; zero does not disable event capture", published, err)
	}
}

// Native tests.rs:388
// command_interval_skips_capture_until_due_and_failed_refresh_preserves_bytes:
// a due refresh whose observation fails is an error and keeps the bytes, a
// later one publishes, the interval is then counted from that capture, and
// a configured small interval is honoured strictly.
func TestWorkspaceFailedDueRefreshKeepsTheBytesAndASmallIntervalIsHonoured(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	const socket = "/tmp/example/socket"
	at := func(captured int, name string) Snapshot {
		t.Helper()
		snapshot, err := DecodeSnapshot(snapshotFixture(t, socket, captured, 1))
		if err != nil {
			t.Fatal(err)
		}
		snapshot.Windows[0].Name = name
		return snapshot
	}
	refresh := func(now uint64, observe func() (Snapshot, error)) (published, observed bool, err error) {
		published, err = captureTmuxEvent(t.Context(), root, socket, &now, func(context.Context) (Snapshot, error) {
			observed = true
			return observe()
		})
		return published, observed, err
	}
	if published, err := captureTmuxEvent(t.Context(), root, socket, nil, func(context.Context) (Snapshot, error) { return at(1, "first layout"), nil }); err != nil || !published {
		t.Fatalf("the first capture = %v, %v", published, err)
	}
	latest := filepath.Join(root.Dir, "workspace", digestHex([]byte(socket)), "latest.json")
	old, err := os.ReadFile(latest)
	if err != nil {
		t.Fatal(err)
	}
	never := func() (Snapshot, error) { return Snapshot{}, errors.New("not due") }
	if published, observed, err := refresh(60_001, never); published || observed || err != nil {
		t.Fatalf("a refresh at the interval exactly = %v, observed %v, %v", published, observed, err)
	}
	refused := errors.New("capture refused")
	if published, observed, err := refresh(60_002, func() (Snapshot, error) { return Snapshot{}, refused }); published || !observed || !errors.Is(err, refused) {
		t.Fatalf("a failed due refresh = %v, observed %v, %v; want its error", published, observed, err)
	}
	if kept, err := os.ReadFile(latest); err != nil || !bytes.Equal(kept, old) {
		t.Fatalf("a failed due refresh changed the snapshot: %v", err)
	}
	if published, _, err := refresh(60_002, func() (Snapshot, error) { return at(60_002, "changed layout"), nil }); err != nil || !published {
		t.Fatalf("the due refresh after the failure = %v, %v", published, err)
	}
	if published, observed, err := refresh(60_003, never); published || observed || err != nil {
		t.Fatalf("a refresh one millisecond after a capture = %v, observed %v, %v", published, observed, err)
	}
	if err := os.WriteFile(root.Config, []byte(`{"workspace":{"snapshotIntervalMs":2}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if published, observed, err := refresh(60_004, never); published || observed || err != nil {
		t.Fatalf("a refresh at the small interval exactly = %v, observed %v, %v", published, observed, err)
	}
	if published, _, err := refresh(60_005, func() (Snapshot, error) { return at(60_005, "small interval"), nil }); err != nil || !published {
		t.Fatalf("a refresh past the small interval = %v, %v", published, err)
	}
	if err := os.WriteFile(root.Config, []byte(`{"workspace":{"snapshotIntervalMs":0}}`), 0600); err != nil {
		t.Fatal(err)
	}
	if published, observed, err := refresh(1<<62, never); published || observed || err != nil {
		t.Fatalf("a refresh at interval zero = %v, observed %v, %v; want events only", published, observed, err)
	}
	if published, err := captureTmuxEvent(t.Context(), root, socket, nil, func(context.Context) (Snapshot, error) { return at(60_006, "event capture"), nil }); err != nil || !published {
		t.Fatalf("an event at interval zero = %v, %v", published, err)
	}
}
