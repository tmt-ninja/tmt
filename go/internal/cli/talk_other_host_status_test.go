package cli

import (
	"context"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native delivery::status (delivery.rs :339-392) is one function for every
// host (host/driver.rs status :232-260): the host's probe of the bound pane
// (Gone is Offline; anything but Present decides nothing), and for a
// present pane the process observation of the RECORDED runtime: one that
// ended and was not replaced is Offline after recovery's write.
func TestTalkAvailabilityOnAnExternalHostIsNativeStatus(t *testing.T) {
	records, recipient, _ := requestIdentitiesFixture()
	runtimeKey := core.ProcessIncarnation{PID: 30, StartIdentity: "old-agent"}
	bound := func(session core.BindingSessionState) core.Binding {
		return core.Binding{
			ID: "owned-binding", IdentityID: recipient.ID, PaneID: "fixture_1", PanePID: 20, PaneIncarnation: new("pane-start"),
			Server:  core.ServerEvidence{Host: "fixture", Socket: "/private/tmp/go-talk-fixture.sock", ID: "server", PID: 10, StartTime: "start"},
			Session: session,
		}
	}
	plain := "bash"
	recorded := core.BindingSessionState{RuntimeState: "running", LastTransition: new("started"), Runtime: &runtimeKey}
	for _, tc := range []struct {
		name      string
		session   core.BindingSessionState
		present   bool // the pane is in the host's answer, with this binding's marker
		answered  bool // the host answered at all
		liveness  runtime.State
		offline   bool
		notAgent  bool
		wantReads int
		wantLost  bool
	}{
		{name: "the pane is gone", session: recorded, answered: true, offline: true, wantReads: 1},
		{name: "the host did not answer", session: recorded, wantReads: 1},
		{name: "present, the recorded runtime is gone", session: recorded, answered: true, present: true, liveness: runtime.Gone,
			offline: true, wantReads: 2, wantLost: true},
		{name: "present, the recorded runtime is alive", session: recorded, answered: true, present: true, liveness: runtime.Alive, wantReads: 2},
		{name: "present, no recorded runtime", session: core.BindingSessionState{RuntimeState: "unknown"}, answered: true, present: true, wantReads: 2},
		{name: "present, a plain program", session: core.BindingSessionState{RuntimeState: "unknown", PlainProgram: &plain},
			answered: true, present: true, notAgent: true, wantReads: 2},
		{name: "a plain program whose pane is gone", session: core.BindingSessionState{RuntimeState: "unknown", PlainProgram: &plain},
			answered: true, offline: true, wantReads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			binding := bound(tc.session)
			marker := binding.Marker(*recipient)
			var reads int
			var lost bool
			var writes []string
			repo := &talkRecoveryRepo{callerBindingRepo: callerBindingRepo{row: binding, writes: &writes}, preferred: core.DriverCodex}
			repo.lost = func(core.Identity, core.Binding) *core.Binding {
				lost = true
				repo.row.Session.RuntimeState = "ended"
				return &repo.row
			}
			app := application{
				store: talkRecoveryStore{tx: listingTestTx{identities: records.records, bindings: repo}},
				live: liveTalkHost{
					hostProbe: func(_ context.Context, _ home.Root, _ core.Identity, observed core.Binding) core.EndpointProbe {
						reads++
						if !tc.answered {
							return core.EndpointProbe{}
						}
						probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: observed.Server}
						if tc.present {
							probe.Panes = []core.PaneObservation{{ID: observed.PaneID, PID: observed.PanePID,
								Incarnation: observed.PaneIncarnation, Marker: &marker}}
						}
						return probe
					},
					runtimeLiveness: func(context.Context, core.ProcessIncarnation) (runtime.State, error) { return tc.liveness, nil },
					replacement: func(context.Context, uint64, core.DriverName) (core.ProcessIncarnation, error) {
						return core.ProcessIncarnation{}, nil
					},
				},
			}
			_, availability, err := app.talkRecipientAvailability(t.Context(), home.Root{Dir: t.TempDir()}, *recipient, &binding)
			if err != nil || availability.offline != tc.offline || (availability.notAgent != nil) != tc.notAgent {
				t.Errorf("availability = %+v, %v; want offline %t, not an agent %t", availability, err, tc.offline, tc.notAgent)
			}
			if reads != tc.wantReads || lost != tc.wantLost {
				t.Errorf("status reads %d, runtime loss written %t; want %d, %t", reads, lost, tc.wantReads, tc.wantLost)
			}
			if !reflect.DeepEqual(writes, []string(nil)) {
				t.Errorf("a status read wrote %v", writes)
			}
		})
	}
}
