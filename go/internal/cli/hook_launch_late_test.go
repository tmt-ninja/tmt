package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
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
			if _, failure := alive.startedElsewhere(ctx, identitySelection{explicit: new("fixture")}); failure == nil || failure.Code != "ALREADY_RUNNING" ||
				!strings.Contains(failure.Message, "pane %1") || !strings.Contains(failure.Suggestion, "Ctrl-C") {
				t.Errorf("a resume beside a live launch: %+v", failure)
			}
			held := alive
			held.process = func(context.Context, int) (runtime.Observation, error) {
				return runtime.Observation{State: runtime.Suspended, Incarnation: runtime.Incarnation{PID: 12, Start: hookStart}}, nil
			}
			if _, failure := held.startedElsewhere(ctx, identitySelection{explicit: new("fixture")}); failure == nil {
				t.Error("a resume beside a suspended launch was let through")
			}
			for name, seen := range map[string]runtime.Observation{
				"ended":             {State: runtime.Gone},
				"nobody has reaped": {State: runtime.UnreapedZombie},
				"has another's PID": {State: runtime.Alive, Incarnation: runtime.Incarnation{PID: 12, Start: "ps-v1:Thu Dec 24 10:00:00 2026"}},
			} {
				dead := alive
				dead.process = func(context.Context, int) (runtime.Observation, error) { return seen, nil }
				if _, failure := dead.startedElsewhere(ctx, identitySelection{explicit: new("fixture")}); failure != nil {
					t.Errorf("a resume after a launch that %s: %+v", name, failure)
				}
			}

			if err := store.Write(ctx, func(tx ports.StoreTx) error { return tc.since(tx, intent.Expected) }); err != nil {
				t.Fatal(err)
			}
			// Only the start that still has the member records its options.
			plan := &startOptionsPlan{driver: core.DriverClaude, record: &core.StartOptions{Kept: []string{"--chrome"}}}
			if err := recordStartOptions(ctx, store, intent.Expected, owner, plan, uint64(now.UnixMilli())); err != nil {
				t.Fatal(err)
			}
			if err := store.Read(ctx, func(tx ports.StoreTx) error {
				record, err := tx.Bindings().ReadStartOptions(id, core.DriverClaude)
				if (record.Options != nil) != tc.want {
					t.Errorf("options recorded: %+v; wanted some: %v", record.Options, tc.want)
				}
				return err
			}); err != nil {
				t.Fatal(err)
			}
			for _, owner := range []*core.ProcessIncarnation{&owner, nil} {
				// A newer start of the same pane shows only in the launches.
				want := tc.want || owner == nil && tc.name == "a newer start in the same pane"
				if failure := stillThisStart(ctx, store, intent.Expected, owner, uint64(now.UnixMilli())); (failure == nil) != want {
					t.Errorf("the last look before the agent (launch %v): %+v; wanted a start: %v", owner != nil, failure, want)
				}
			}
			got, err := hookLaunchCoordinator{store: store, now: func() time.Time { return now }, late: true}.admit(ctx, &intent, child, "", nil)
			if (got != nil) != tc.want || !tc.want && !errors.Is(err, errHookLaunchChanged) {
				t.Errorf("a late record: %+v, %v; wanted one: %v", got, err, tc.want)
			}
		})
	}
}

// A stop, unbind or removal calls off the waiting starts of that member only,
// whether they were asked for by name or by ID.
func TestTakingAMemberOutCallsOffItsWaitingStart(t *testing.T) {
	t.Parallel()
	root := home.Root{Dir: t.TempDir()}
	id := core.IdentityID("04de7153-8b12-4665-8fba-718e358fa68c")
	byName, nameDone := waitForStore(t.Context(), root, "FIXTURE")
	byID, idDone := waitForStore(t.Context(), root, string(id))
	other, otherDone := waitForStore(t.Context(), root, "Other")
	defer nameDone()
	defer idDone()
	if left := takeOut(t.Context(), root, id, "Fixture"); len(left) != 0 {
		t.Fatal(left)
	}
	if storage.StillWanted(byName) || storage.StillWanted(byID) || !storage.StillWanted(other) {
		t.Errorf("wanted: by name %v, by ID %v, another member %v", storage.StillWanted(byName), storage.StillWanted(byID), storage.StillWanted(other))
	}
	if failure := calledOff(byName, bindingUnverified()); failure.Code != "START_CALLED_OFF" {
		t.Errorf("the start says %+v", failure)
	}
	// Without its mark the start goes on: the agent runs, nobody took it out.
	agentStarted(other)
	if !storage.StillWanted(other) {
		t.Error("a start whose agent runs counts as called off")
	}
	otherDone()
	if left, err := filepath.Glob(filepath.Join(root.Dir, "starting", "*")); err != nil || len(left) != 0 {
		t.Errorf("marks left: %v, %v", left, err)
	}
}

// What cannot be written of the one is no reason to leave out the other.
func TestTakingAMemberOutForgetsItAlsoWhenAMarkStays(t *testing.T) {
	t.Parallel()
	root := home.Root{Dir: t.TempDir()}
	for _, name := range []string{"starting", "workspace"} {
		if err := os.WriteFile(filepath.Join(root.Dir, name), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	left := takeOut(t.Context(), root, "04de7153-8b12-4665-8fba-718e358fa68c", "Fixture")
	if want := []string{filepath.Join(root.Dir, "starting"), filepath.Join(root.Dir, "workspace")}; !slices.Equal(left, want) {
		t.Errorf("not written: %v, want %v", left, want)
	}
}

// A killed start leaves its mark, and the next start of any member clears it.
func TestAStartClearsOldMarks(t *testing.T) {
	t.Parallel()
	root := home.Root{Dir: t.TempDir()}
	_, _ = waitForStore(t.Context(), root, "Killed")
	marks := func() []string {
		found, err := filepath.Glob(filepath.Join(root.Dir, "starting", "*"))
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	old := marks()
	if len(old) != 1 {
		t.Fatalf("marks: %v", old)
	}
	_, done := waitForStore(t.Context(), root, "Second")
	if len(marks()) != 2 {
		t.Errorf("a young mark was cleared: %v", marks())
	}
	done()
	before := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(old[0], before, before); err != nil {
		t.Fatal(err)
	}
	_, done = waitForStore(t.Context(), root, "Third")
	done()
	if len(marks()) != 0 {
		t.Errorf("marks left: %v", marks())
	}
}
