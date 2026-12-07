package cli

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// TestCheckOfAListedMemberMakesOneScopedListing drives check's one
// observation of a named tmux member through the real adapter for a pane
// that IS listed: exactly one scoped list-panes (native's snapshot,
// tmux/mod.rs observe_snapshot :550-571, reads the server only for a pane
// that is not listed), no second probe, and the capture reads the same
// pane. A listed pane whose process start cannot be read is not proof: it
// stays the endpoint failure and writes nothing.
func TestCheckOfAListedMemberMakesOneScopedListing(t *testing.T) {
	const psRow = "433 Sat Jan  1 00:00:00 2000 S\n"
	for _, tc := range []struct {
		name string
		ps   string
		code string
	}{
		{name: "active", ps: psRow},
		{name: "process start missing", code: "RECONCILIATION_FAILED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			world := t.TempDir()
			store, err := storage.Open(ctx, storagetest.Seed(t, filepath.Join(world, "state")))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			server := core.ServerEvidence{Host: "tmux", ID: "11111111-1111-4111-8111-111111111111",
				Socket: filepath.Join(world, "private.sock"), PID: 432, StartTime: "124"}
			// The start the adapter reads for the fixture's ps row.
			starts, err := (runtime.Observer{Process: checkPaneLookupRunner(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
				return ports.Bounded{Stdout: []byte(psRow)}, nil
			})}).ObserveStarts(ctx, []int{433})
			if err != nil || !starts[433].Valid() {
				t.Fatalf("fixture start = %+v, %v", starts, err)
			}
			start := starts[433].Start
			member := core.Identity{ID: "33333333-3333-4333-8333-333333333333", Name: "worker", CanonicalName: "worker", Lifetime: core.LifetimeSaved}
			binding := core.Binding{ID: "44444444-4444-4444-8444-444444444444", IdentityID: member.ID, Server: server,
				PaneID: "%9", PanePID: 433, PaneIncarnation: &start}
			reservation := core.BindingReservation{Target: binding,
				Publisher: core.ProcessIncarnation{PID: binding.PanePID, StartIdentity: start}, CreatedAtMs: 100, ExpiresAtMs: 1000}
			if err := store.Write(ctx, func(tx ports.StoreTx) error {
				if err := tx.Identities().Insert(member, 100); err != nil {
					return err
				}
				if ok, err := tx.Bindings().Reserve(reservation, nil); err != nil || !ok {
					return fmt.Errorf("reserve the fixture binding: %t, %v", ok, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := store.Write(ctx, func(tx ports.StoreTx) error {
				if bound, err := tx.Bindings().Activate(reservation, nil, 101); err != nil || bound == nil {
					return fmt.Errorf("activate the fixture binding: %v", err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			if err := store.Read(ctx, func(tx ports.StoreTx) error {
				identity, err := tx.Identities().FindByID(member.ID)
				if err != nil || identity == nil {
					return fmt.Errorf("read the fixture identity: %v", err)
				}
				stored, err := tx.Bindings().FindByIdentity(member.ID)
				if err != nil || stored == nil {
					return fmt.Errorf("read the fixture binding: %v", err)
				}
				member, binding = *identity, *stored
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			marker := fmt.Sprintf(`{"version":1,"globalIdentity":{"name":%q,"canonicalName":%q,"identityId":%q,"bindingId":%q,"serverId":%q,"panePid":%d}}`,
				member.Name, member.CanonicalName, member.ID, binding.ID, server.ID, binding.PanePID)
			var issued []string
			client := tmux.Client{Path: "/fixture/tmux", Process: checkPaneLookupRunner(func(_ context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				if spec.Path == "/bin/ps" {
					issued = append(issued, "ps")
					if tc.ps == "" {
						return ports.Bounded{ExitCode: 1}, nil
					}
					return ports.Bounded{Stdout: []byte(tc.ps)}, nil
				}
				if len(spec.Args) < 4 || spec.Args[1] != "-S" || spec.Args[2] != server.Socket || spec.Args[3] != "list-panes" ||
					!strings.Contains(strings.Join(spec.Args, " "), binding.PaneID) {
					t.Fatalf("unexpected host command: %v", spec.Args)
				}
				issued = append(issued, spec.Args[3])
				row := strings.Join([]string{server.Socket, server.ID, "432", server.StartTime, binding.PaneID, "433", marker}, "\t")
				return ports.Bounded{Stdout: []byte(row + "\n")}, nil
			})}
			pane := ports.PaneRef{Server: server.Socket, PaneID: binding.PaneID}
			var captured []ports.PaneRef
			app := application{store: store, tmux: func() (tmux.Client, error) { return client, nil },
				caller: callerSelector{probe: func(context.Context, ports.PaneRef) (core.EndpointProbe, error) {
					t.Fatal("check made a second probe of the pane")
					return core.EndpointProbe{}, nil
				}},
				live: liveTalkHost{capture: func(_ context.Context, got ports.PaneRef, _ ports.CaptureOpts) (ports.Screen, error) {
					captured = append(captured, got)
					return ports.Screen{Pane: got, Text: "screen\n"}, nil
				}}}
			report := app.checkTmuxMember(ctx, home.Root{}, "worker", member, binding, 2, nil, nil)
			if !slices.Equal(issued, []string{"list-panes", "ps"}) {
				t.Errorf("host commands = %v, want one scoped list-panes and the pane's start", issued)
			}
			var stored *core.Binding
			if err := store.Read(ctx, func(tx ports.StoreTx) (err error) {
				stored, err = tx.Bindings().FindByIdentity(member.ID)
				return err
			}); err != nil || stored == nil {
				t.Fatalf("the binding was not kept: %v, %v", stored, err)
			}
			if tc.code != "" {
				if failure, ok := report.(*output.Failure); !ok || failure.Code != tc.code || len(captured) != 0 {
					t.Fatalf("check = %#v, captures %v; want %s and no capture", report, captured, tc.code)
				}
				return
			}
			result, ok := report.(checkReport)
			if !ok || result.Pane != binding.PaneID || result.Output != "screen\n" || !slices.Equal(captured, []ports.PaneRef{pane}) {
				t.Fatalf("check = %#v, captures %v; want one capture of %v", report, captured, pane)
			}
		})
	}
}
