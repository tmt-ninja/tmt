package cli

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// A late record is written only for the launch that still owns the member
// (#9066). A rename keeps the member, so it keeps the record too.
func TestALateRecordNeedsTheSameLaunch(t *testing.T) {
	id := core.IdentityID("04de7153-8b12-4665-8fba-718e358fa68c")
	owner := core.ProcessIncarnation{PID: 12, StartIdentity: hookStart}
	child := core.ProcessIncarnation{PID: 13, StartIdentity: hookStart}
	now := time.UnixMilli(2400)
	for _, tc := range []struct {
		name  string
		since func(ports.StoreTx, core.Binding) error
		want  bool
	}{
		{"nothing changed", func(ports.StoreTx, core.Binding) error { return nil }, true},
		{"the member was renamed", func(tx ports.StoreTx, _ core.Binding) error {
			identity, err := tx.Identities().FindByID(id)
			if err != nil {
				return err
			}
			next, err := core.ValidateName("Another")
			if err != nil {
				return err
			}
			_, err = tx.Identities().Rename(*identity, next, 2300)
			return err
		}, true},
		{"the member was unbound", func(tx ports.StoreTx, binding core.Binding) error {
			ok, err := tx.Bindings().Detach(binding, 2300)
			if err == nil && !ok {
				err = errors.New("not detached")
			}
			return err
		}, false},
		{"a newer start in the same pane", func(tx ports.StoreTx, binding core.Binding) error {
			ok, err := tx.Bindings().CreateLaunchIntent(ports.LaunchIntent{Expected: binding, Driver: core.DriverClaude,
				Owner: core.ProcessIncarnation{PID: 77, StartIdentity: hookStart}, CreatedAtMs: 2300, ExpiresAtMs: 9000})
			if err == nil && !ok {
				err = errors.New("no second launch")
			}
			return err
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			store, err := storage.Open(ctx, storagetest.Seed(t, filepath.Join(t.TempDir(), "state")))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = store.Close() })
			start := hookStart
			reservation := core.BindingReservation{Target: core.Binding{ID: "6c57fcc9-96b1-4022-b071-870b81288814", IdentityID: id,
				PaneID: "%1", PanePID: 14, PaneIncarnation: &start,
				Server: core.ServerEvidence{Host: "tmux", ID: "server-id", Socket: "/test/private", PID: 15, StartTime: "1700000000"}},
				Publisher: owner, CreatedAtMs: 2000, ExpiresAtMs: 3000}
			intent := hookLaunchIntent{Driver: core.DriverClaude, Owner: owner, CreatedAtMs: 2200, ExpiresAtMs: 9000}
			if err := store.Write(ctx, func(tx ports.StoreTx) error {
				if err := tx.Identities().Insert(core.Identity{ID: id, Name: "Fixture", CanonicalName: "fixture", Lifetime: core.LifetimeSaved}, 1000); err != nil {
					return err
				}
				if ok, err := tx.Bindings().Reserve(reservation, nil); err != nil || !ok {
					return errors.Join(err, errors.New("no reservation"))
				}
				binding, err := tx.Bindings().Activate(reservation, nil, 2100)
				if err != nil {
					return err
				}
				intent.Expected = *binding
				if ok, err := tx.Bindings().CreateLaunchIntent(intent); err != nil || !ok {
					return errors.Join(err, errors.New("no launch"))
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}

			// Until its agent is recorded, a live launch keeps others from starting it.
			alive := bindingCLI{store: store, lookup: func(string) (string, bool) { return "", false }, now: func() uint64 { return 2300 }, process: func(_ context.Context, pid int) (runtime.Observation, error) {
				return runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{PID: pid, Start: hookStart}}, nil
			}}
			if _, failure := alive.startedElsewhere(ctx, identitySelection{explicit: new("fixture")}); failure == nil || failure.Code != "ALREADY_RUNNING" {
				t.Errorf("a resume beside a live launch: %+v", failure)
			}
			ended := alive
			ended.process = func(context.Context, int) (runtime.Observation, error) {
				return runtime.Observation{State: runtime.Gone}, nil
			}
			if _, failure := ended.startedElsewhere(ctx, identitySelection{explicit: new("fixture")}); failure != nil {
				t.Errorf("a resume after the launch ended: %+v", failure)
			}

			if err := store.Write(ctx, func(tx ports.StoreTx) error { return tc.since(tx, intent.Expected) }); err != nil {
				t.Fatal(err)
			}
			got, err := hookLaunchCoordinator{store: store, now: func() time.Time { return now }, late: true}.admit(ctx, &intent, child, "", nil)
			if (got != nil) != tc.want || !tc.want && !errors.Is(err, errHookLaunchChanged) {
				t.Errorf("a late record: %+v, %v; wanted one: %v", got, err, tc.want)
			}
		})
	}
}
