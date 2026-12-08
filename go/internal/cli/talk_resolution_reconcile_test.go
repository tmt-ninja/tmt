package cli

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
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
			resolved, failure := app.resolveTalkRecipient(t.Context(), home.Root{}, "Worker", *recipient, &binding)
			if resolved != nil || !reflect.DeepEqual(failure, inactive) {
				t.Errorf("resolved %+v, failure %+v, want %+v", resolved, failure, inactive)
			}
			if !reflect.DeepEqual(writes, tc.writes) {
				t.Errorf("writes = %v, want %v", writes, tc.writes)
			}
		})
	}
}

// The same reconcile for a recipient on an external host: native's
// resolve_identity is one function for every host, and its snapshot there is
// the driver's (host/external/session.rs snapshot :589-605). A pane the
// driver still shows without this binding's marker is detached and refused
// before anything is stored; a driver that is not approved is
// recipient_failure's own refusal (target.rs :176-190).
func TestTalkResolutionReconcilesAnExternalHostsSnapshot(t *testing.T) {
	records, recipient, _ := requestIdentitiesFixture()
	binding := core.Binding{
		ID: "owned-binding", IdentityID: recipient.ID, PaneID: "fixture_1", PanePID: 20, PaneIncarnation: new("pane-start"),
		Server:  core.ServerEvidence{Host: "fixture", Socket: "/private/tmp/go-talk-fixture.sock", ID: "server", PID: 10, StartTime: "start"},
		Session: core.BindingSessionState{RuntimeState: "unknown"},
	}
	marker := binding.Marker(*recipient)
	foreign := marker
	foreign.BindingID = "another-binding"
	pane := func(marker *core.BindingMarker) core.EndpointProbe {
		return core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server,
			Panes: []core.PaneObservation{{ID: binding.PaneID, PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: marker}}}
	}
	hint := "A saved identity without an active pane receives plain `" + flavor.Binary +
		" talk <identity> <message>` through its inbox; run the command again."
	inactive := &output.Failure{Code: "NAME_NOT_FOUND", Status: 3, Message: "Identity 'Worker' is not active.", Suggestion: hint}
	for _, tc := range []struct {
		name     string
		probe    core.EndpointProbe
		err      error
		resolved bool
		failure  *output.Failure
		writes   []string
	}{
		{name: "active", probe: pane(&marker), resolved: true, writes: []string{"touch"}},
		{name: "the marker is missing", probe: pane(nil), failure: inactive, writes: []string{"detach"}},
		{name: "the marker is another binding's", probe: pane(&foreign), failure: inactive, writes: []string{"detach"}},
		{name: "the pane is gone", probe: core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server},
			failure: inactive, writes: []string{"detach"}},
		{name: "the driver is not approved", err: host.ErrDriverUnavailable, failure: &output.Failure{Code: "RECONCILIATION_FAILED", Status: 1,
			Message:    "Host driver 'fixture' is unavailable or not approved. No pane input occurred.",
			Suggestion: "Run " + flavor.Binary + " driver install <driver-path> to review and approve the driver, then retry this command."}},
		// Go's own sentence, in no native source: an external error that
		// is not a driver's (open in PORTING, the endpoint sentence).
		{name: "the snapshot failed", err: errors.New("fixture"), failure: &output.Failure{Code: "RECONCILIATION_FAILED", Status: 1,
			Message:    "Could not verify the recipient's tmux endpoint.",
			Suggestion: "Restore access to the fixture server at '/private/tmp/go-talk-fixture.sock' and retry this command."}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var writes []string
			repo := &talkRecoveryRepo{callerBindingRepo: callerBindingRepo{row: binding, writes: &writes}}
			app := application{store: talkRecoveryStore{tx: listingTestTx{identities: records.records, bindings: repo}},
				live: liveTalkHost{hostSnapshot: func(context.Context, home.Root, core.Binding) (core.EndpointProbe, error) {
					return tc.probe, tc.err
				}}}
			resolved, failure := app.resolveTalkRecipient(t.Context(), home.Root{}, "Worker", *recipient, &binding)
			if (resolved != nil) != tc.resolved || !reflect.DeepEqual(failure, tc.failure) {
				t.Errorf("resolved %+v, failure %+v, want resolved %t, %+v", resolved, failure, tc.resolved, tc.failure)
			}
			if !reflect.DeepEqual(writes, tc.writes) {
				t.Errorf("writes = %v, want %v", writes, tc.writes)
			}
		})
	}
}
