package cli

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// Native reserve (binding/operations.rs:519-543), the state behind
// publication-race.e2e 'serializes … on the same pane': while one bind
// holds a live reservation of a pane, another name's bind of that pane is
// PANE_ALREADY_BOUND (status 5); the same name on another pane, held only
// by the identity's reservation, stays RECONCILIATION_FAILED; and a
// reservation whose publisher is gone is not reported as a bound pane.
func TestReserveRefusesAPaneAnotherBindIsPublishing(t *testing.T) {
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	alive := map[int]bool{os.Getpid(): true}
	b := bindingCLI{store: store, now: func() uint64 { return 1000 },
		process: func(_ context.Context, pid int) (runtime.Observation, error) {
			if alive[pid] {
				return runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{PID: pid, Start: "ps-v1:Sun Dec 6 09:42:24 2026"}}, nil
			}
			return runtime.Observation{State: runtime.Gone}, nil
		}}
	selection := func(text string) bindingSelection {
		name, err := core.ValidateName(text)
		if err != nil {
			t.Fatal(err)
		}
		return bindingSelection{name: name}
	}
	target := func(id, pane string) core.Binding {
		return core.Binding{ID: core.BindingID(id), PaneID: pane, PanePID: 42,
			Server: core.ServerEvidence{Host: "tmux", ID: "server-1", Socket: "/tmp/private-test/s", PID: 7, StartTime: "1"}}
	}
	if _, _, created, failure := b.reserveBinding(t.Context(), selection("Anchor"), bindingEntry{},
		target("11111111-1111-4111-8111-111111111111", "%1")); failure != nil || !created {
		t.Fatalf("first reservation: created=%v %+v", created, failure)
	}
	for _, tc := range []struct {
		name, bind, pane, code string
		status                 int
	}{
		{"different name on the same pane", "Challenger", "%1", "PANE_ALREADY_BOUND", 5},
		{"different name on another pane", "Other", "%2", "", 0},
	} {
		_, _, _, failure := b.reserveBinding(t.Context(), selection(tc.bind), bindingEntry{},
			target("22222222-2222-4222-8222-22222222222"+tc.pane[1:], tc.pane))
		switch {
		case tc.code == "" && failure != nil:
			t.Errorf("%s: %+v", tc.name, failure)
		case tc.code != "" && (failure == nil || failure.Code != tc.code || failure.Status != tc.status):
			t.Errorf("%s: %+v, want %s status %d", tc.name, failure, tc.code, tc.status)
		}
	}
	// The observed reservation disappears between the observation and the
	// write (the publisher check runs between them): Unverified, as
	// native's two-sided comparison answers.
	observe := b.process
	calls := 0
	b.process = func(ctx context.Context, pid int) (runtime.Observation, error) {
		// The first read is the new publisher's own; the second is the
		// observed reservation's publisher, after the observation.
		if calls++; calls != 2 {
			return observe(ctx, pid)
		}
		if err := store.Write(ctx, func(tx ports.StoreTx) error {
			held, err := tx.Bindings().FindReservationByEndpoint(core.EndpointKey{Host: "tmux", ServerID: "server-1", PaneID: "%2"})
			if err != nil || held == nil {
				return err
			}
			_, err = tx.Bindings().ReleaseReservation(*held)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return observe(ctx, pid)
	}
	if _, _, _, failure := b.reserveBinding(t.Context(), selection("Gone"), bindingEntry{},
		target("44444444-4444-4444-8444-444444444444", "%2")); failure == nil || failure.Code != "RECONCILIATION_FAILED" || failure.Status != 1 {
		t.Fatalf("disappeared reservation: %+v", failure)
	}
	b.process = observe
}

// Native reserve (binding/operations.rs:540-569) for a publisher that died
// between reserving and publishing: its reservation of the pane (no marker
// on the pane) and its reservation of the same identity for another pane
// are finished and the bind proceeds; a live reservation of the identity
// elsewhere stays Unverified. A caller that did not read the pane's marker
// (the remembered bind, the built-in run) keeps the refusal on any host.
func TestReserveRecoversADeadPublishersReservation(t *testing.T) {
	const first, second = "ps-v1:Sun Dec 6 09:42:24 2026", "ps-v1:Mon Dec 7 09:42:24 2026"
	selection := func(text string, markerRead bool) bindingSelection {
		name, err := core.ValidateName(text)
		if err != nil {
			t.Fatal(err)
		}
		return bindingSelection{name: name, markerRead: markerRead}
	}
	target := func(host, id, pane string) core.Binding {
		return core.Binding{ID: core.BindingID(id), PaneID: pane, PanePID: 42,
			Server: core.ServerEvidence{Host: host, ID: "server-1", Socket: "/tmp/private-test/s", PID: 7, StartTime: "1"}}
	}
	for _, tc := range []struct {
		name, host, bind, pane string
		publisherDies          bool
		sameIdentity           bool
		markerRead             bool
		code                   string
	}{
		{"stale reservation of the pane, no marker", "tmux", "Late", "%1", true, false, true, ""},
		{"stale reservation of the identity elsewhere", "tmux", "Anchor", "%2", true, true, true, ""},
		{"live reservation of the identity elsewhere", "tmux", "Anchor", "%2", false, true, true, "RECONCILIATION_FAILED"},
		{"live reservation of the pane", "tmux", "Late", "%1", false, false, true, "PANE_ALREADY_BOUND"},
		{"stale reservation of a guarded external pane", "herdr", "Late", "%1", true, false, true, ""},
		{"stale reservation, marker not read (tmux)", "tmux", "Late", "%1", true, false, false, "RECONCILIATION_FAILED"},
		{"stale reservation, marker not read (external)", "herdr", "Late", "%1", true, false, false, "RECONCILIATION_FAILED"},
	} {
		root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
		store, err := storage.Open(t.Context(), root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		start := first
		b := bindingCLI{store: store, now: func() uint64 { return 1000 },
			process: func(_ context.Context, pid int) (runtime.Observation, error) {
				return runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{PID: pid, Start: start}}, nil
			}}
		anchor, _, _, failure := b.reserveBinding(t.Context(), selection("Anchor", true), bindingEntry{},
			target(tc.host, "11111111-1111-4111-8111-111111111111", "%1"))
		if failure != nil {
			t.Fatalf("%s: first reservation: %+v", tc.name, failure)
		}
		if tc.publisherDies {
			// The same PID under another start: the first publisher is gone.
			start = second
		}
		existing := bindingEntry{}
		if tc.sameIdentity {
			existing.identity = anchor
		}
		_, reserved, _, failure := b.reserveBinding(t.Context(), selection(tc.bind, tc.markerRead), existing,
			target(tc.host, "22222222-2222-4222-8222-222222222222", tc.pane))
		switch {
		case tc.code == "" && failure != nil:
			t.Errorf("%s: refused: %+v", tc.name, failure)
		case tc.code != "" && (failure == nil || failure.Code != tc.code):
			t.Errorf("%s: %+v, want %s", tc.name, failure, tc.code)
		}
		if tc.code != "" {
			continue
		}
		// The dead publisher's reservation is gone and only the new one is held.
		if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
			for _, pane := range []string{"%1", "%2"} {
				held, err := tx.Bindings().FindReservationByEndpoint(core.EndpointKey{Host: tc.host, ServerID: "server-1", PaneID: pane})
				if err != nil {
					return err
				}
				if want := pane == tc.pane; (held != nil) != want || want && held.Target.ID != reserved.Target.ID {
					t.Errorf("%s: reservation of %s = %+v", tc.name, pane, held)
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
}
