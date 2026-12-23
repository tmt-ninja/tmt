package tick

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

type storedWork struct {
	needed bool
	err    error
}

func (s storedWork) ClockNeeded(context.Context) (bool, error) { return s.needed, s.err }

func TestReadServiceNeed(t *testing.T) {
	dir := t.TempDir()
	root := home.Root{Dir: dir, Config: filepath.Join(dir, "config.json")}
	configure := func(text string) {
		t.Helper()
		if err := os.WriteFile(root.Config, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(step string, store storedWork, want ServiceNeed) {
		t.Helper()
		if got, err := ReadServiceNeed(t.Context(), root, store); err != nil || got != want {
			t.Fatalf("%s: %+v, %v; want %+v", step, got, err, want)
		}
	}
	idle, work := storedWork{}, storedWork{needed: true}
	check("new home", idle, ServiceNeed{Mode: ServiceAuto})
	check("stored work", work, ServiceNeed{Mode: ServiceAuto, Scheduled: true})

	socket := filepath.Join(dir, "tmux.sock")
	store := filepath.Join(dir, "workspace", fmt.Sprintf("%x", sha256.Sum256([]byte(socket))))
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	data, err := workspace.EncodeSnapshot(workspace.Snapshot{
		CapturedAtMs: 1, Server: workspace.SnapshotServer{Socket: socket, Process: core.ProcessIncarnation{PID: 10, StartIdentity: "start"}},
		Sessions: []workspace.SnapshotSession{{ID: "$0", Name: "one", Windows: []workspace.SnapshotLink{{Window: "@0", Active: true}}}},
		Windows:  []workspace.SnapshotWindow{{ID: "@0", Name: "window", Width: 80, Height: 24, Layout: "captured", VisibleLayout: "captured", ActivePane: "%0"}},
		Panes:    []workspace.SnapshotPane{{ID: "%0", Window: "@0", Cwd: dir, Width: 80, Height: 24}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(store, "latest.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	check("recorded workspace", idle, ServiceNeed{Mode: ServiceAuto, Scheduled: true})
	configure(`{"workspace":{"snapshotIntervalMs":0}}`)
	check("no refresh by commands", idle, ServiceNeed{Mode: ServiceAuto, Scheduled: true})
	configure(`{"workspace":{"snapshotEnabled":false}}`)
	check("snapshots off", idle, ServiceNeed{Mode: ServiceAuto})
	configure(`{"service":{"mode":"manual"}}`)
	check("manual mode", work, ServiceNeed{Mode: ServiceManual, Scheduled: true})

	// No clock starts on a guess.
	broken := errors.New("store")
	if _, err := ReadServiceNeed(t.Context(), root, storedWork{err: broken}); !errors.Is(err, broken) {
		t.Fatalf("store error = %v", err)
	}
	configure(`{"service":{"mode":"sometimes"}}`)
	if _, err := ReadServiceNeed(t.Context(), root, work); err == nil {
		t.Fatal("an unknown mode was accepted")
	}
}
