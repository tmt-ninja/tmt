package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type adoptionHostFake struct {
	probe     core.EndpointProbe
	probeErr  error
	serverID  string
	published []core.Binding
	refuse    bool
}

func (h *adoptionHostFake) ProbeBinding(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
	return h.probe, h.probeErr
}

func (h *adoptionHostFake) EnsureServerIDForPane(_ context.Context, frozen tmux.PaneSnapshot) (string, error) {
	if frozen.Server.ID != h.probe.Server.ID || frozen.Process.PID != h.probe.Panes[0].PID {
		return "", errors.New("unexpected snapshot")
	}
	return h.serverID, nil
}

func (h *adoptionHostFake) PublishBinding(_ context.Context, binding core.Binding, _ core.Identity) (bool, error) {
	h.published = append(h.published, binding)
	return !h.refuse, nil
}

// Adoption binds only a live pane that still runs the recorded agent, and
// gives the imported rows the tmt-go server ID the server carries.
func TestImportNativeAdoptionBindsOnlyTheLiveRecordedAgent(t *testing.T) {
	const nativeID, goID = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	const agentStart = "ps-v1:Sat Jan 1 00:00:00 2000"
	identity := core.Identity{ID: "33333333-3333-4333-8333-333333333333", Name: "Worker", CanonicalName: "worker"}
	server := core.ServerEvidence{Host: "tmux", Socket: "/private/tmp/adopt/s", ID: nativeID, PID: 10, StartTime: "server-start"}
	binding := core.Binding{ID: "44444444-4444-4444-8444-444444444444", IdentityID: identity.ID, Server: server,
		PaneID: "%3", PanePID: 20, PaneIncarnation: new("pane-start"),
		Session: core.BindingSessionState{Runtime: &core.ProcessIncarnation{PID: 30, StartIdentity: agentStart}}}
	live := func() core.EndpointProbe {
		observed := server
		observed.ID = goID
		return core.EndpointProbe{State: core.EndpointProbeLive, Server: observed,
			Panes: []core.PaneObservation{{ID: "%3", PID: 20, Incarnation: new("pane-start")}}}
	}
	agent := func(start string) func(context.Context, int) (runtime.Observation, error) {
		return func(_ context.Context, pid int) (runtime.Observation, error) {
			return runtime.Observation{State: runtime.Alive, Incarnation: runtime.Incarnation{PID: pid, Start: start}}, nil
		}
	}
	for _, tc := range []struct {
		name, reason, start string
		probe               func() core.EndpointProbe
		probeErr            error
		enrolled, refuse    bool
	}{
		{name: "adopted", start: agentStart, probe: live},
		{name: "pane gone", reason: "is gone", start: agentStart, probe: func() core.EndpointProbe { return core.EndpointProbe{} }},
		{name: "server unreachable", reason: "is gone", start: agentStart, probe: live, probeErr: errors.New("no server")},
		{name: "server restarted", reason: "was restarted", start: agentStart, probe: func() core.EndpointProbe {
			probe := live()
			probe.Server.StartTime = "later"
			return probe
		}},
		{name: "pane respawned", reason: "now runs another process", start: agentStart, probe: func() core.EndpointProbe {
			probe := live()
			probe.Panes[0].PID, probe.Panes[0].Incarnation = 21, new("other-start")
			return probe
		}},
		{name: "agent replaced", reason: "no longer runs", start: "ps-v1:Sat Jan 1 00:00:01 2000", probe: live},
		{name: "channel", reason: "message channel", start: agentStart, probe: live, enrolled: true},
		{name: "foreign Go marker", reason: "already carries another tmt-go binding", start: agentStart, probe: live, refuse: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			nativeRoot := t.TempDir()
			if tc.enrolled {
				dir := filepath.Join(nativeRoot, "channels", "codex")
				if err := os.MkdirAll(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, string(binding.ID)+".json"), []byte("{}"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			host := &adoptionHostFake{probe: tc.probe(), probeErr: tc.probeErr, serverID: goID, refuse: tc.refuse}
			var rekeyed []string
			adoption := importAdoption{host: host, process: agent(tc.start), nativeRoot: nativeRoot,
				rekey: func(_ context.Context, recorded core.ServerEvidence, id string) error {
					rekeyed = append(rekeyed, recorded.ID+">"+id)
					return nil
				}}
			moved := map[core.ServerEvidence]string{}
			reason, err := adoption.adoptOne(t.Context(), identity, binding, moved)
			if err != nil {
				t.Fatal(err)
			}
			if tc.reason == "" {
				if reason != "" || len(host.published) != 1 || host.published[0].Server.ID != goID ||
					len(rekeyed) != 1 || rekeyed[0] != nativeID+">"+goID || moved[server] != goID {
					t.Fatalf("adoption = %q, published %+v, rekeyed %v", reason, host.published, rekeyed)
				}
				return
			}
			if !strings.Contains(reason, tc.reason) {
				t.Fatalf("reason = %q, want %q", reason, tc.reason)
			}
			if tc.refuse != (len(host.published) == 1) {
				t.Fatalf("published %+v for a skipped member", host.published)
			}
		})
	}
}
