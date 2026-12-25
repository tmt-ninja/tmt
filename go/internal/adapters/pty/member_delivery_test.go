//go:build darwin || linux

package pty

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/internal/ptyprotocol"
)

func waitShellInFront(t *testing.T, pid uint64) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); !errors.Is(runtime.RefuseShell(t.Context(), pid), runtime.ErrShellInFront); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the shell did not come to the front")
		}
	}
}

func TestDeliverMemberChecksChannelAndDoesNotSubmitAfterCancel(t *testing.T) {
	for _, mode := range []string{"submitted", "guarded", "canceled after paste", "shell", "shell after paste"} {
		t.Run(mode, func(t *testing.T) {
			program := "IFS= read -r input; printf 'got <%s>\\n' \"$input\""
			switch mode {
			case "shell":
				program = "exec /bin/sh -i"
			case "shell after paste":
				program = "stty raw -echo; head -c 15 >/dev/null; stty sane; exec /bin/sh -i"
			}
			address := jobFixture(t, ports.ProcessSpec{Path: "/bin/sh", Args: []string{"-c", program}}, 90*time.Second)
			root := home.Root{Dir: filepath.Dir(filepath.Dir(address.Name))}
			client := connectMemberService(t, address)
			state := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlInspect})
			starts, err := (runtime.Observer{Process: process.Runner{}}).ObserveStarts(t.Context(), []int{int(state.PanePID), os.Getpid()})
			pane, supervisor := starts[int(state.PanePID)], starts[os.Getpid()]
			if err != nil || !pane.Valid() || !supervisor.Valid() {
				t.Fatalf("fixture starts = %+v, %v", starts, err)
			}
			id := core.Identity{ID: fixtureMemberIdentity, Name: "Worker", CanonicalName: "worker"}
			binding := core.Binding{ID: fixtureMemberBinding, IdentityID: id.ID, PaneID: "job",
				PanePID: uint64(pane.PID), PaneIncarnation: &pane.Start,
				Server: core.ServerEvidence{Host: "pty", Socket: address.Name, PID: uint64(supervisor.PID),
					StartTime: supervisor.Start, ID: "3fa85f64-5717-4562-b3fc-2c963f66afa6"}}
			marker, err := json.Marshal(driverprotocol.Marker{Name: string(id.Name), CanonicalName: id.CanonicalName,
				IdentityID: string(id.ID), BindingID: string(binding.ID), ServerID: binding.Server.ID, PanePID: binding.PanePID})
			if err != nil {
				t.Fatal(err)
			}
			if reply := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlPublishIf,
				PanePID: state.PanePID, Key: "worker", Marker: string(marker)}); !reply.Applied {
				t.Fatalf("fixture binding refused: %+v", reply)
			}
			switch mode {
			case "submitted":
				got, err := DeliverMember(t.Context(), root, id, binding, "literal payload", 0, false)
				if err != nil || got != ports.DeliveryDelivered {
					t.Fatalf("delivery = %v, %v", got, err)
				}
				waitMemberOutput(t, client, "got <literal payload>")
			case "guarded":
				dir := channel.ClaudeDirectory(root)
				if err := os.Mkdir(dir, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, string(binding.ID)+".json"), []byte("invalid"), 0600); err != nil {
					t.Fatal(err)
				}
				got, err := DeliverMember(t.Context(), root, id, binding, "literal payload", 0, false)
				if got != ports.DeliveryNotStarted || !errors.Is(err, delivery.ErrChannelEvidence) {
					t.Fatalf("guard = %v, %v", got, err)
				}
			case "shell", "shell after paste":
				want, before := ports.DeliveryNotStarted, time.Duration(0)
				if mode == "shell after paste" {
					want, before = ports.DeliveryUncertain, 2*time.Second
				} else {
					// Its prompt can come before this client, so no output shows it.
					waitShellInFront(t, binding.PanePID)
				}
				got, err := DeliverMember(t.Context(), root, id, binding, "echo literal-$((1))", before, false)
				if got != want || !errors.Is(err, runtime.ErrShellInFront) {
					t.Fatalf("a shell in front = %v, %v", got, err)
				}
			case "canceled after paste":
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				type result struct {
					outcome ports.DeliveryOutcome
					err     error
				}
				done := make(chan result, 1)
				go func() {
					outcome, err := DeliverMember(ctx, root, id, binding, "literal payload", time.Minute, false)
					done <- result{outcome, err}
				}()
				waitMemberOutput(t, client, "literal payload")
				cancel()
				got := <-done
				if got.outcome != ports.DeliveryUncertain || !errors.Is(got.err, context.Canceled) {
					t.Fatalf("canceled delivery = %+v", got)
				}
				if state := memberControl(t, client, ptyprotocol.Control{Tag: ptyprotocol.ControlInspect}); state.Ended != nil {
					t.Fatalf("canceled paste submitted: %+v", state)
				}
			}
		})
	}
}
