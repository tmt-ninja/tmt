package cli

import (
	"context"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// Native target.rs resolve_identity (:135-168) reconciles EVERY fresh
// snapshot of a named recipient's server (core binding/observation.rs
// current_presence: reconcile_observed, then only an Active row is a
// presence) and answers from the committed row before anything is stored.
// A pane that is there without its marker, or with another binding's, and a
// pane that is gone, are therefore refused at preparation with
// NAME_NOT_FOUND, and the reconcile has already detached the binding.
func TestTalkResolutionReconcilesAListedPaneThatIsNotActive(t *testing.T) {
	records, recipient, _ := requestIdentitiesFixture()
	binding := core.Binding{
		ID: "owned-binding", IdentityID: recipient.ID, PaneID: "%7", PanePID: 20, PaneIncarnation: new("pane-start"),
		Server:  core.ServerEvidence{Host: "tmux", Socket: "/private/tmp/go-talk-fixture.sock", ID: "server", PID: 10, StartTime: "start"},
		Session: core.BindingSessionState{RuntimeState: "unknown"},
	}
	foreign := binding.Marker(*recipient)
	foreign.BindingID = "another-binding"
	pane := func(marker *core.BindingMarker) core.EndpointProbe {
		return core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server,
			Panes: []core.PaneObservation{{ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: marker}}}
	}
	inactive := &output.Failure{Code: "NAME_NOT_FOUND", Status: 3, Message: "Identity 'Worker' is not active.",
		Suggestion: "A saved identity without an active pane receives plain `" + flavor.Binary +
			" talk <identity> <message>` through its inbox; run the command again."}
	for _, tc := range []struct {
		name   string
		probe  core.EndpointProbe
		writes []string
	}{
		{"the marker is missing", pane(nil), []string{"detach"}},
		{"the marker is another binding's", pane(&foreign), []string{"detach"}},
		{"the pane is gone", core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server}, []string{"detach"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes []string
			repo := &talkRecoveryRepo{callerBindingRepo: callerBindingRepo{row: binding, writes: &writes}}
			app := application{store: talkRecoveryStore{tx: listingTestTx{identities: records.records, bindings: repo}},
				live: liveTalkHost{listing: func(context.Context, core.Binding) (core.EndpointProbe, error) { return tc.probe, nil }}}
			resolved, failure := app.resolveTalkRecipient(t.Context(), "Worker", *recipient, &binding)
			if resolved != nil || !reflect.DeepEqual(failure, inactive) {
				t.Errorf("resolved %+v, failure %+v, want %+v", resolved, failure, inactive)
			}
			if !reflect.DeepEqual(writes, tc.writes) {
				t.Errorf("writes = %v, want %v", writes, tc.writes)
			}
		})
	}
}
