//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type unconfirmedFenceStore struct {
	ports.Store
	ports.StoreTx
	ports.BindingRepo
	fence func(core.Binding) (*core.Binding, error)
	calls int
}

func (s *unconfirmedFenceStore) Write(_ context.Context, fn func(ports.StoreTx) error) error {
	return fn(s)
}
func (s *unconfirmedFenceStore) Bindings() ports.BindingRepo { return s }
func (s *unconfirmedFenceStore) FenceUnconfirmedRuntime(expected core.Binding) (*core.Binding, error) {
	s.calls++
	return s.fence(expected)
}

// Native can_admit (run_command/run.rs:548-605) then, for a resume,
// check_process (run_command/resume.rs:66-89) on the bound row's recorded
// process.
func TestForegroundLaunchAdmissionMatchesNativeOutcomes(t *testing.T) {
	exact := runtime.Incarnation{PID: 4242, Start: "ps-v1:Mon Dec 7 01:00:00 2026"}
	identity := core.Identity{ID: "11111111-1111-4111-8111-111111111111", Name: "Direct", Lifetime: core.LifetimeSaved}
	binding := core.Binding{ID: "b1", IdentityID: identity.ID, PaneID: "%1", Session: core.BindingSessionState{RuntimeState: "running",
		Runtime: &core.ProcessIncarnation{PID: uint64(exact.PID), StartIdentity: exact.Start}}}
	const attached = "An agent is still attached to this pane (possibly suspended). Resume it with fg or exit it first."
	reused := runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{PID: exact.PID, Start: "ps-v1:Thu Jan 1 00:00:00 1970"}}
	for _, tc := range []struct {
		name     string
		resume   bool
		observed runtime.Observation
		want     string // failure prefix; "" launches
		admit    bool
		fenced   bool
	}{
		{"live", false, runtime.Observation{State: runtime.Alive, Incarnation: exact}, attached, false, false},
		{"stopped", false, runtime.Observation{State: runtime.Suspended, Incarnation: exact}, attached, false, false},
		{"resume live", true, runtime.Observation{State: runtime.Alive, Incarnation: exact}, attached, false, false},
		{"resume unknown", true, runtime.Observation{}, "TMT could not read process 4242 of Direct, which may still run in pane %1. No new agent was launched.", false, false},
		{"gone", false, runtime.Observation{State: runtime.Gone}, "", true, false},
		{"resume gone", true, runtime.Observation{State: runtime.Gone}, "", true, false},
		{"reused pid", false, reused, "", true, false},
		{"unknown", false, runtime.Observation{}, "", false, true},
	} {
		unknown := binding
		unknown.Session.RuntimeState = "unknown"
		store := &unconfirmedFenceStore{fence: func(expected core.Binding) (*core.Binding, error) {
			if expected.ID != binding.ID {
				t.Fatalf("%s fenced %+v", tc.name, expected)
			}
			return &unknown, nil
		}}
		entry := bindingEntry{identity: &identity, binding: &binding}
		var stderr bytes.Buffer
		observe := func(context.Context, int) (runtime.Observation, error) { return tc.observed, nil }
		admit, failure := foregroundLaunchAdmissionWith(t.Context(), observe, store, &entry, tc.resume, &stderr)
		switch {
		case tc.want == "" && failure != nil, tc.want != "" && (failure == nil || failure.Status != 5 || !strings.HasPrefix(failure.Message, tc.want)):
			t.Fatalf("%s = %+v, want %q", tc.name, failure, tc.want)
		case admit != tc.admit || (store.calls == 1) != tc.fenced:
			t.Fatalf("%s admit=%t fences=%d", tc.name, admit, store.calls)
		}
		if tc.fenced {
			// The launch keeps the observed row; its intent then refuses the
			// fenced one, as native's does.
			if entry.binding.Session.RuntimeState != "running" ||
				!strings.Contains(stderr.String(), "automatic delivery is off for this run: TMT can't confirm who owns this pane; retry after this command exits") {
				t.Fatalf("%s binding=%+v stderr=%q", tc.name, entry.binding.Session, stderr.String())
			}
		} else if stderr.Len() != 0 {
			t.Fatalf("%s stderr = %q", tc.name, stderr.String())
		}
	}
	t.Run("stopped owner retained as Unknown", func(t *testing.T) {
		// Native admission.rs:172-186 retains a stopped launch owner as
		// Unknown, and run.rs:548-605 still refuses a duplicate.
		retained := binding
		retained.Session.RuntimeState = "unknown"
		entry := bindingEntry{identity: &identity, binding: &retained}
		store := &unconfirmedFenceStore{fence: func(core.Binding) (*core.Binding, error) {
			t.Fatal("duplicate launch tried to rewrite the retained owner")
			return nil, nil
		}}
		observe := func(_ context.Context, pid int) (runtime.Observation, error) {
			if pid != exact.PID {
				t.Fatalf("observed pid %d, want %d", pid, exact.PID)
			}
			return runtime.Observation{State: runtime.Suspended, Incarnation: exact}, nil
		}
		var stderr bytes.Buffer
		admit, failure := foregroundLaunchAdmissionWith(t.Context(), observe, store, &entry, false, &stderr)
		if admit || failure == nil || failure.Status != 5 || failure.Message != attached || stderr.Len() != 0 {
			t.Fatalf("duplicate = %t, %+v, stderr %q", admit, failure, stderr.String())
		}
	})
	changed := &unconfirmedFenceStore{fence: func(core.Binding) (*core.Binding, error) { return nil, nil }}
	entry := bindingEntry{identity: &identity, binding: &binding}
	unknown := func(context.Context, int) (runtime.Observation, error) { return runtime.Observation{}, nil }
	if _, failure := foregroundLaunchAdmissionWith(t.Context(), unknown, changed, &entry, false, &bytes.Buffer{}); failure == nil ||
		failure.Status != 5 || failure.Message != "The runtime attachment changed before launch; no command was launched." {
		t.Fatalf("changed row = %+v", failure)
	}
	observe := func(context.Context, int) (runtime.Observation, error) {
		t.Fatal("observed a binding with no recorded process")
		return runtime.Observation{}, nil
	}
	entry = bindingEntry{identity: &identity, binding: &core.Binding{PaneID: "%1"}}
	if admit, failure := foregroundLaunchAdmissionWith(t.Context(), observe, changed, &entry, true, &bytes.Buffer{}); !admit || failure != nil {
		t.Fatalf("no recorded process = %t %+v", admit, failure)
	}
}
