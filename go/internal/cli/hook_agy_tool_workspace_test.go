package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/agy"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type agyToolStore struct {
	ports.Store
	waitingSince *uint64
	observed     bool
	err          error
}

func (s agyToolStore) Write(_ context.Context, fn func(ports.StoreTx) error) error {
	return fn(agyToolTx{store: s})
}

type agyToolTx struct {
	ports.StoreTx
	store agyToolStore
}

func (tx agyToolTx) Bindings() ports.BindingRepo { return agyToolBindings{store: tx.store} }

type agyToolBindings struct {
	ports.BindingRepo
	store agyToolStore
}

func (b agyToolBindings) ObserveAgyToolActivity(ports.AgyToolActivityObservation) (*uint64, bool, error) {
	return b.store.waitingSince, b.store.observed, b.store.err
}

// An Agy tool event names its bound server for the hook's workspace capture
// when the observation was verified and either committed or needed no
// change, and not when it was declined, as native names it for every bound
// main event that got through its commit (provider_hook_command.rs
// observe_bound_main_event_with :2755-2758, commit_main_event_turn_with
// :2910-2937); a finished tool with no waiting period names none
// (observe_activity_event :2484-2507). Storage says which through observed.
func TestAgyToolActivityNamesItsServerWhenObserved(t *testing.T) {
	server := core.ServerEvidence{Host: "tmux", Socket: "/tmp/private-test", ID: "fixture", PID: 42, StartTime: "1700000000"}
	since := uint64(7)
	for _, tc := range []struct {
		name  string
		store agyToolStore
		named bool
	}{
		{"committed while waiting", agyToolStore{waitingSince: &since, observed: true}, true},
		{"committed or unchanged, not waiting", agyToolStore{observed: true}, true},
		{"declined, unmatched or a finish with no waiting period", agyToolStore{}, false},
		{"the write failed", agyToolStore{observed: true, err: errors.New("fixture")}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state := &hookBudgetState{}
			ctx := context.WithValue(t.Context(), hookBudgetKey{}, state)
			target := ports.AgyHookTarget{}
			target.Binding.Server = server
			recordAgyToolActivity(ctx, tc.store, target, nil, core.ProcessIncarnation{PID: 43, StartIdentity: "fixture"},
				agy.ToolActivity{Session: "fixture-session"})
			if named := state.workspace != nil && *state.workspace == server; named != tc.named {
				t.Fatalf("workspace = %+v, want named=%t", state.workspace, tc.named)
			}
		})
	}
}
