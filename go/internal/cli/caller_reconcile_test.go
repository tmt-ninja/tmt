package cli

import (
	"context"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type reconcileTestStore struct {
	ports.Store
	tx    ports.StoreTx
	calls *[]string
}

func (s reconcileTestStore) Read(_ context.Context, fn func(ports.StoreTx) error) error {
	*s.calls = append(*s.calls, "read")
	return fn(s.tx)
}

func (s reconcileTestStore) Write(_ context.Context, fn func(ports.StoreTx) error) error {
	*s.calls = append(*s.calls, "write")
	return fn(s.tx)
}

// Native binding::pane_presence commits its reconciliation in its own binding
// transaction before identity_context answers: a marker-mismatched saved
// binding is detached even though the command then refuses
// (TestUnverifiedRoleProcess); an active one is touched; an explicit
// selector reconciles nothing.
func TestImplicitCallerReconcilesItsPaneBeforeTheCommand(t *testing.T) {
	server := core.ServerEvidence{Host: "tmux", ID: "server", Socket: "/private/server", PID: 3, StartTime: "1"}
	member := core.Identity{ID: "member", Name: "Alice", CanonicalName: "alice", Lifetime: core.LifetimeSaved}
	binding := core.Binding{ID: "bound", IdentityID: member.ID, Server: server, PaneID: "%1", PanePID: 4}
	name := "Alice"
	for _, tc := range []struct {
		name     string
		marker   string
		explicit bool
		want     []string
	}{
		{name: "marker mismatch detaches before refusing", marker: "rewritten", want: []string{"write", "detach", "read"}},
		{name: "active binding is touched", marker: "bound", want: []string{"write", "touch", "read"}},
		{name: "explicit selector reconciles nothing", marker: "rewritten", explicit: true, want: []string{"read"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []string
			write := func(action string, got core.Binding, _ uint64) (bool, error) {
				if got != binding {
					t.Fatalf("%s wrote %+v", action, got)
				}
				calls = append(calls, action)
				return true, nil
			}
			tx := listingTestTx{
				identities: listingTestIdentities{identityRepoFake: identityRepoFake{byID: map[core.IdentityID]*core.Identity{member.ID: &member}}},
				bindings:   listingTestBindings{callerBindingRepo: callerBindingRepo{row: binding}, write: write},
			}
			store := reconcileTestStore{tx: tx, calls: &calls}
			probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: server, Panes: []core.PaneObservation{{ID: "%1", PID: 4,
				Marker: &core.BindingMarker{Name: member.Name, CanonicalName: member.CanonicalName, IdentityID: member.ID,
					BindingID: core.BindingID(tc.marker), ServerID: server.ID, PanePID: 4}}}}
			selected := identitySelection{claim: callerClaim{pane: ports.PaneRef{Server: server.Socket, PaneID: "%1"}}, probe: probe}
			if !tc.explicit {
				var want core.IdentityID
				if tc.marker == "bound" {
					want = member.ID
				}
				if id := previewRuleActor(t.Context(), store, selected.claim, probe); id != want || !slices.Equal(calls, []string{"read"}) {
					t.Fatalf("simulation caller %q calls %v", id, calls)
				}
				calls = nil
			}
			if tc.explicit {
				selected = identitySelection{explicit: &name}
			}
			var resolved *core.Identity
			err := reconciled(store, selected).Read(t.Context(), func(ports.StoreTx) error {
				resolved = &member
				return nil
			})
			if err != nil || !slices.Equal(calls, tc.want) || resolved == nil {
				t.Fatalf("calls %v (error %v), want %v", calls, err, tc.want)
			}
		})
	}
}
