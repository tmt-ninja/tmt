//go:build darwin || linux

package host

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestExternalDeliveryFencesPromptAndPasteAndNeverReplays(t *testing.T) {
	for _, tc := range []struct {
		name    string
		prompt  bool
		reply   driverprotocol.ErrorCode
		want    ports.DeliveryOutcome
		calls   []string
		failure error
	}{
		{"submitted", true, "", ports.DeliveryDelivered, []string{"snapshot", "prompt"}, nil},
		{"unsupported", true, driverprotocol.ErrorUnsupported, ports.DeliveryNotStarted, []string{"snapshot", "prompt"}, ErrExternalPromptUnsupported},
		{"no agent", true, driverprotocol.ErrorNoAgent, ports.DeliveryNotStarted, []string{"snapshot", "prompt"}, ErrExternalPromptUnsupported},
		{"blocked", true, driverprotocol.ErrorBlocked, ports.DeliveryNotStarted, []string{"snapshot", "prompt"}, ErrExternalAwaitingApproval},
		{"prompt only", true, "", ports.DeliveryNotStarted, []string{"snapshot"}, ErrDriverUnavailable},
		{"unknown reply", true, driverprotocol.ErrorFailed, ports.DeliveryUncertain, []string{"snapshot", "prompt"}, nil},
		{"staged paste and enter", false, "", ports.DeliveryDelivered, []string{"snapshot", "paste", "snapshot", "enter"}, nil},
		{"canceled after paste", false, "", ports.DeliveryUncertain, []string{"snapshot", "paste"}, context.Canceled},
		{"guarded prompt", true, "", ports.DeliveryNotStarted, []string{"snapshot"}, delivery.ErrChannelEvidence},
		{"guarded paste", false, "", ports.DeliveryNotStarted, []string{"snapshot"}, delivery.ErrChannelEvidence},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, entry := fixtureDriverApproval(t)
			if errors.Is(tc.failure, ErrDriverUnavailable) {
				var caps driverprotocol.Capabilities
				if err := json.Unmarshal(entry.Capabilities, &caps); err != nil {
					t.Fatal(err)
				}
				caps.Ops = slices.DeleteFunc(caps.Ops, func(op string) bool { return op == "input" })
				var err error
				entry.Capabilities, err = json.Marshal(caps)
				if err != nil {
					t.Fatal(err)
				}
				writeFixtureApproval(t, root, entry)
			}
			identity := core.Identity{ID: "9cb70dcb-d0ec-45aa-af4c-333177c98940", Name: "Worker", CanonicalName: "worker"}
			expected := "ps-v1:Sat Jan 1 00:00:01 2000"
			binding := core.Binding{ID: "c094d147-ccf4-40df-b8b6-32a0d28a9aee", IdentityID: identity.ID,
				Server: fixtureFocusServer(), PaneID: "fixture_1", PanePID: 202, PaneIncarnation: &expected}
			marker := driverprotocol.Marker{Name: "Worker", CanonicalName: "worker", IdentityID: string(identity.ID),
				BindingID: string(binding.ID), ServerID: binding.Server.ID, PanePID: binding.PanePID}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if errors.Is(tc.failure, delivery.ErrChannelEvidence) {
				dir := channel.ClaudeDirectory(root)
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, string(binding.ID)+".json"), []byte("invalid"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var calls []string
			runner := externalRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Path == "/bin/ps" {
					return ports.Bounded{Stdout: []byte("201 Sat Jan  1 00:00:00 2000 S\n202 Sat Jan  1 00:00:01 2000 S\n")}, nil
				}
				op := fixtureCheckDriverCall(t, spec, entry)
				switch op {
				case "snapshot":
					calls = append(calls, op)
					return fixtureHostAnswer(t, driverprotocol.SnapshotResponse{Panes: []driverprotocol.Pane{
						{ID: binding.PaneID, PanePID: binding.PanePID, Command: "claude", Marker: &marker},
					}}), nil
				case "prompt":
					var req driverprotocol.Request[driverprotocol.PromptRequest]
					if err := json.Unmarshal(spec.Stdin, &req); err != nil || req.Body.Socket != discoverySocket ||
						req.Body.PaneID != binding.PaneID || req.Body.Text != "literal payload" {
						t.Fatalf("prompt request %s: %v", spec.Stdin, err)
					}
					calls = append(calls, op)
					if tc.reply != "" {
						data, err := json.Marshal(map[string]any{"error": driverprotocol.NewDriverError(tc.reply, "fixture refusal")})
						if err != nil {
							t.Fatal(err)
						}
						return ports.Bounded{Stdout: data}, nil
					}
				case "input":
					var req driverprotocol.Request[driverprotocol.InputRequest]
					if err := json.Unmarshal(spec.Stdin, &req); err != nil || req.Body.Socket != discoverySocket ||
						req.Body.PaneID != binding.PaneID || req.Body.Enter && req.Body.Text != "" ||
						!req.Body.Enter && req.Body.Text != "literal payload" {
						t.Fatalf("input request %s: %v", spec.Stdin, err)
					}
					if req.Body.Enter {
						calls = append(calls, "enter")
					} else {
						calls = append(calls, "paste")
						if tc.failure == context.Canceled {
							cancel()
						}
					}
				default:
					t.Fatalf("unexpected op %s", op)
				}
				return fixtureHostAnswer(t, struct{}{}), nil
			})
			var got ports.DeliveryOutcome
			var err error
			if tc.prompt {
				got, err = PromptExternal(ctx, root, runner, identity, binding, "literal payload")
			} else {
				got, err = DeliverExternal(ctx, root, runner, identity, binding, "literal payload", time.Millisecond)
			}
			if got != tc.want || !slices.Equal(calls, tc.calls) || tc.failure != nil && !errors.Is(err, tc.failure) ||
				tc.want == ports.DeliveryDelivered && err != nil {
				t.Fatalf("delivery = %v, calls %v, %v", got, calls, err)
			}
		})
	}
}
