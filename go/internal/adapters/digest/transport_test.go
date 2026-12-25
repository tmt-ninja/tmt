package digest

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/userstate"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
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

type digestProcessFunc func(context.Context, ports.ProcessSpec) (ports.Bounded, error)

func (f digestProcessFunc) Run(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
	return f(ctx, spec)
}

func TestExternalDigestIdleKeepsActivePaneWithoutSampledStart(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	path := filepath.Join(root.Dir, "fixture-driver")
	executable := []byte("#!/bin/sh\nexit 97\n")
	if err := os.WriteFile(path, executable, 0700); err != nil {
		t.Fatal(err)
	}
	fingerprint, err := sys.FingerprintPath(path)
	if err != nil {
		t.Fatal(err)
	}
	registry, err := json.Marshal(map[string]any{"version": 1, "drivers": []any{map[string]any{
		"name": "fixture", "path": path, "digest": fmt.Sprintf("%x", sha256.Sum256(executable)), "fingerprint": fingerprint,
		"protocol": 1, "approvedAtMs": 1, "capabilities": json.RawMessage(`{"protocols":[1],"kind":"host","name":"fixture","version":"1","ops":["snapshot","input","prompt"],"paneId":{"prefix":"fixture_"}}`),
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root.Dir, "drivers.json"), registry, 0600); err != nil {
		t.Fatal(err)
	}

	entries, err := host.ReadDriverInventory(t.Context(), root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("inventory = %+v, %v", entries, err)
	}
	if err := userstate.ApprovePrograms(t.Context(), root, entries[0].Program()); err != nil {
		t.Fatal(err)
	}

	const start = "Mon Jan 2 15:04:05 2006"
	program := clitest.PaneProgram(t)
	identity := core.Identity{ID: "9cb70dcb-d0ec-45aa-af4c-333177c98943", Name: "Worker", CanonicalName: "worker"}
	binding := core.Binding{
		ID: "c094d147-ccf4-40df-b8b6-32a0d28a9ab1", IdentityID: identity.ID,
		Server: core.ServerEvidence{Host: "fixture", ID: "f1f1f1f1-0000-4000-8000-000000000004", Socket: filepath.Join(root.Dir, "driver.sock"), PID: 39, StartTime: "ps-v1:" + start},
		PaneID: "fixture_1", PanePID: uint64(program), PaneIncarnation: new("ps-v1:" + start),
		Session: core.BindingSessionState{RuntimeState: "running", ProviderSessionID: new("thread"),
			Runtime: &core.ProcessIncarnation{PID: 42, StartIdentity: "ps-v1:" + start}},
	}
	launch := core.DigestLaunchFence{Expected: binding, Driver: core.DriverAgy, ProviderSession: "thread"}
	for _, tc := range []struct {
		name                              string
		markerDrift, startConflict, ready bool
	}{
		{name: "unsampled pane", ready: true},
		{name: "marker drift", markerDrift: true},
		{name: "known pane start conflict", startConflict: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			marker := binding.Marker(identity)
			if tc.markerDrift {
				marker.BindingID = "2c9e7d04-cd8c-41ca-a933-2907707b3646"
			}
			pane, err := json.Marshal(map[string]any{
				"name": marker.Name, "canonicalName": marker.CanonicalName, "identityId": marker.IdentityID,
				"bindingId": marker.BindingID, "serverId": marker.ServerID, "panePid": marker.PanePID,
			})
			if err != nil {
				t.Fatal(err)
			}
			batches, runtimeReads, sends := 0, 0, 0
			runner := digestProcessFunc(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				var answer string
				switch spec.Path {
				case "/usr/bin/env":
					switch spec.Args[len(spec.Args)-1] {
					case "snapshot":
						answer = fmt.Sprintf(`{"ok":{"panes":[{"id":"fixture_1","target":null,"cwd":null,"command":"agy","panePid":%d,"suggestedName":null,"marker":%s}]}}`, program, pane)
					case "prompt":
						var request struct {
							Socket string `json:"socket"`
							PaneID string `json:"paneId"`
							Text   string `json:"text"`
						}
						if err := json.Unmarshal(spec.Stdin, &request); err != nil || request.Socket != binding.Server.Socket ||
							request.PaneID != binding.PaneID || request.Text != "checklist" {
							t.Fatalf("wrong prompt request: %+v, %v", request, err)
						}
						sends++
						answer = `{"ok":{}}`
					default:
						t.Fatalf("unexpected host operation: %v", spec.Args)
					}
				case "/bin/ps":
					switch spec.Args[1] {
					case fmt.Sprintf("39,%d", program):
						batches++
						answer = "39 " + start + " S\n"
						if tc.startConflict {
							answer += fmt.Sprintf("%d Mon Jan 2 15:04:06 2006 S\n", program)
						} else if batches == 3 {
							// The independent final sender gets a fresh sample.
							answer += fmt.Sprintf("%d %s S\n", program, start)
						}
					case "42":
						runtimeReads++
						answer = start + " S\n"
					default:
						t.Fatalf("unexpected process observation: %v", spec.Args)
					}
				default:
					t.Fatalf("unexpected executable: %s %v", spec.Path, spec.Args)
				}
				return ports.Bounded{Stdout: []byte(answer)}, nil
			})
			guard := nonTmuxLaunchGuard(root, identity,
				func(context.Context, core.IdentityID) (*core.DigestLaunchFence, error) { return &launch, nil },
				func(context.Context) (*core.ResumeSnapshot, error) {
					return &core.ResumeSnapshot{Identity: identity, PriorBinding: &binding}, nil
				}, "fixture", 0, runner)
			target, err := guard.Prepare(t.Context(), identity.ID)
			if err != nil || (target != nil) != tc.ready {
				t.Fatalf("idle target ready=%t, want %t: %v", target != nil, tc.ready, err)
			}
			if !tc.ready {
				if batches != 1 || runtimeReads != 0 || sends != 0 {
					t.Fatalf("endpoint refusal: %d snapshots, %d runtime reads, %d sends", batches, runtimeReads, sends)
				}
				return
			}
			outcome, started, err := target.Send(t.Context(), "checklist")
			if err != nil || outcome != ports.DeliveryDelivered || started || sends != 1 || batches != 3 || runtimeReads != 2 {
				t.Fatalf("idle send=%v, started=%t, err=%v; snapshots=%d, runtime reads=%d, sends=%d",
					outcome, started, err, batches, runtimeReads, sends)
			}
		})
	}
}
