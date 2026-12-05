package digest

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type digestPasteHost struct {
	probe core.EndpointProbe
	pane  ports.PaneRef
	input ports.DeliveryInput
	calls int
}

func (h *digestPasteHost) ProbeBinding(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
	return h.probe, nil
}

func (h *digestPasteHost) Deliver(_ context.Context, pane ports.PaneRef, input ports.DeliveryInput) (ports.DeliveryOutcome, error) {
	h.calls++
	h.pane, h.input = pane, input
	return ports.DeliveryDelivered, nil
}

func TestDigestSendUsesLastBoundaryBindingCheck(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	identity := core.Identity{ID: "worker", Name: "Worker", CanonicalName: "worker"}
	incarnation := "observed-pane"
	server := core.ServerEvidence{Host: "tmux", ID: "server", Socket: filepath.Join(root.Dir, "tmux.sock"), PID: 42, StartTime: "server-start"}
	binding := core.Binding{ID: "saved-binding", IdentityID: identity.ID, Server: server, PaneID: "%1", PanePID: 51, PaneIncarnation: &incarnation}
	marker := binding.Marker(identity)
	host := &digestPasteHost{probe: core.EndpointProbe{State: core.EndpointProbeLive, Server: server,
		Panes: []core.PaneObservation{{ID: binding.PaneID, PID: binding.PanePID, Incarnation: &incarnation, Marker: &marker}}}}
	const delay = 32 * time.Millisecond
	send := guardedDigestSend(root, host, nil, delay)
	launch := core.DigestLaunchFence{Expected: binding, Driver: core.DriverCodex}
	const text = "you have 3 messages, 1 urgent: " + flavor.Binary + " inbox"
	outcome, started, err := send(t.Context(), launch, text)
	if err != nil || outcome != ports.DeliveryDelivered || started || host.calls != 1 ||
		host.pane != (ports.PaneRef{Server: server.Socket, PaneID: binding.PaneID}) ||
		!reflect.DeepEqual(host.input, ports.DeliveryInput{Text: text, BeforeSubmit: delay, Submit: []ports.KeyStep{{Key: "Enter"}}}) {
		t.Fatalf("verified paste = %v, %v, %v, host %+v", outcome, started, err, host)
	}
	marker.BindingID = "replacement"
	outcome, started, err = send(t.Context(), launch, text)
	if err == nil || outcome != ports.DeliveryNotStarted || started || host.calls != 1 {
		t.Fatalf("replaced binding reached tmux input: %v, %v, %v, calls %d", outcome, started, err, host.calls)
	}
}

func TestIdleAdvisoryOutcomeNeverRepeatsAnAcceptedOrUncertainSend(t *testing.T) {
	for _, tc := range []struct {
		send              channel.SendOutcome
		receipt           bool
		outcome           ports.DeliveryOutcome
		started, fallback bool
	}{
		{channel.SendUnsupported, false, ports.DeliveryNotStarted, false, true},
		{channel.SendDenied, false, ports.DeliveryNotStarted, false, false},
		{channel.SendUncertain, false, ports.DeliveryUncertain, false, false},
		{channel.SendUnacknowledged, false, ports.DeliveryUncertain, false, false},
		{channel.SendQueued, false, ports.DeliveryDelivered, false, false},
		{channel.SendQueued, true, ports.DeliveryDelivered, true, false},
	} {
		outcome, started, fallback := idleAdvisoryOutcome(channel.PiSendResult{
			SendResult: channel.SendResult{Outcome: tc.send}, Started: tc.receipt,
		})
		if outcome != tc.outcome || started != tc.started || fallback != tc.fallback {
			t.Errorf("send %v (receipt %v): got %v, %v, %v", tc.send, tc.receipt, outcome, started, fallback)
		}
	}
}
