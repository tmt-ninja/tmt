package workspace

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Native reads, before it observes the host, only latest.json, the index
// and the latest generation (workspace.rs read_previous :477-509,
// generations.rs acquire_snapshot :140-157). The other retained generations
// are stat-checked and the protected one read and verified only when a
// changed snapshot is published (generations.rs publish_with :203-211).
// So an unchanged capture spends none of its 200 ms on them, and a damaged
// retained or protected generation refuses a changed capture, not every
// capture.
func TestWorkspaceUnchangedCaptureDoesNotCheckTheOtherRetainedGenerations(t *testing.T) {
	for name, damage := range map[string]func(t *testing.T, path string) error{
		"the protected generation is gone": func(t *testing.T, path string) error {
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			return os.ErrNotExist
		},
		"the protected generation is other bytes": func(t *testing.T, path string) error {
			if err := os.WriteFile(path, []byte(`{"version":1}`), 0600); err != nil {
				t.Fatal(err)
			}
			return errSnapshot
		},
	} {
		t.Run(name, func(t *testing.T) {
			root, socket, store := namedFixture(t)
			root.Config = filepath.Join(root.Dir, "config.json")
			at := func(captured, panes int) Snapshot {
				t.Helper()
				snapshot, err := DecodeSnapshot(snapshotFixture(t, socket, captured, panes))
				if err != nil {
					t.Fatal(err)
				}
				for i := range snapshot.Panes {
					snapshot.Panes[i].Command = nil // Its members can be started, so they are owed.
				}
				return snapshot
			}
			capture := func(snapshot Snapshot) (published, observed bool, err error) {
				published, err = captureTmuxEvent(t.Context(), root, socket, nil, func(context.Context) (Snapshot, error) {
					observed = true
					return snapshot, nil
				})
				return published, observed, err
			}
			// Seed the shrink through the real publisher. Only the two events
			// after damage need to exercise the capture budget and observation.
			for _, snapshot := range []Snapshot{at(1, 4), at(2, 1)} {
				if published, err := PublishRecorded(root, snapshot); err != nil || !published {
					t.Fatalf("setup publication = %v, %v", published, err)
				}
			}
			directory, err := os.Open(store)
			if err != nil {
				t.Fatal(err)
			}
			catalogue, err := readCatalogue(directory)
			_ = directory.Close()
			if err != nil || catalogue == nil || len(catalogue.Entries) != 2 || catalogue.Protected == nil ||
				*catalogue.Protected != catalogue.Entries[0].ID {
				t.Fatalf("setup catalogue = %+v, %v; want two generations with the first protected", catalogue, err)
			}
			wantErr := damage(t, filepath.Join(store, "auto-"+catalogue.Entries[0].ID[2:]+".json"))
			latest := filepath.Join(store, "latest.json")
			before, err := os.ReadFile(latest)
			if err != nil {
				t.Fatal(err)
			}
			published, observed, err := capture(at(3, 1))
			if published || !observed || err != nil {
				t.Errorf("an unchanged capture = published %v, observed %v, %v; want the host observed and nothing published or refused", published, observed, err)
			}
			published, observed, err = capture(at(4, 2))
			if published || !observed || !errors.Is(err, wantErr) {
				t.Errorf("a changed capture = published %v, observed %v, %v; want %v after the observation", published, observed, err, wantErr)
			}
			if after, err := os.ReadFile(latest); err != nil || !bytes.Equal(after, before) {
				t.Errorf("latest.json changed: %v", err)
			}
		})
	}
}
