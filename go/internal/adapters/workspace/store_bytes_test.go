package workspace

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native adapters/src/workspace/tests.rs:541
// tmux_store_bytes_are_unchanged_by_the_shared_store_refactor. Native pins
// one digest over every file a tmux store publishes (the documents, the
// index and the legacy projection, by file name) across four captures of its
// sample: the first, a shrinking and renamed one, the first again, and an
// unchanged repeat. The same sample published by Go must give the same
// digest, which pins Go's store to native's bytes without a tmux server.
func TestWorkspaceTmuxStoreBytesAreNativeBytes(t *testing.T) {
	// Native's documents with "listed" at their end, and the list of owed
	// members with the time of its generation.
	const native = "9f7092a56196ad4931eacf3998b5c8bf31923c59500ee78f70ed06ac2066ea99"
	// Native sample() (tests.rs:4-43).
	sample := func() Snapshot {
		return Snapshot{
			CapturedAtMs: 1,
			Server: SnapshotServer{Socket: "/tmp/example/socket",
				Process: core.ProcessIncarnation{PID: 10, StartIdentity: "native-start"}},
			Sessions: []SnapshotSession{{ID: "$1", Name: "workspace",
				Windows: []SnapshotLink{{Index: 0, Window: "@1", Active: true}}}},
			Windows: []SnapshotWindow{{ID: "@1", Name: "shell", Layout: "abc,80x24,0,0,1",
				VisibleLayout: "abc,80x24,0,0,1", Width: 80, Height: 24, ActivePane: "%1"}},
			Panes: []SnapshotPane{{ID: "%1", Window: "@1", Width: 80, Height: 24, Cwd: "/tmp"}},
		}
	}
	text := func(value string) *string { return &value }
	channel := true
	// tmux_store_fingerprint (tests.rs:493-538): one annotated identity, then
	// the same layout without it and with the window renamed.
	annotated := sample()
	annotated.Panes[0].Identity = &SnapshotIdentity{ID: "4f1e7a6c-5a2b-4c3d-8e9f-0a1b2c3d4e5f", Name: "seat",
		Lifetime: "saved", Binding: "binding-1", Harness: text("codex"), Session: text("session-1"),
		Mode: text("default"), Channel: &channel}
	wide := sample()
	wide.Windows[0].Name = "renamed"

	root := home.Root{Dir: t.TempDir()}
	store := filepath.Join(root.Dir, "workspace", digestHex([]byte(annotated.Server.Socket)))
	if err := os.MkdirAll(store, 0700); err != nil {
		t.Fatal(err)
	}
	for at, document := range []Snapshot{annotated, wide, annotated, annotated} {
		document.CapturedAtMs = uint64(at + 1)
		if _, err := PublishRecorded(root, document); err != nil {
			t.Fatalf("capture %d: %v", at+1, err)
		}
	}
	entries, err := os.ReadDir(store)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		if entry.Name() != "publication.lock" {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	var all []byte
	for _, name := range names {
		body, err := os.ReadFile(filepath.Join(store, name))
		if err != nil {
			t.Fatal(err)
		}
		all = append(append(append(append(all, name...), 0), body...), 0)
	}
	sum := sha256.Sum256(all)
	if got := hex.EncodeToString(sum[:]); got != native {
		for _, name := range names {
			body, _ := os.ReadFile(filepath.Join(store, name))
			t.Logf("%s (%d bytes): %s", name, len(body), body)
		}
		t.Fatalf("tmux store digest = %s, want %s", got, native)
	}
}
