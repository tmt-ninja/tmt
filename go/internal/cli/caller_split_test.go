//go:build darwin || linux

package cli

import (
	"context"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// The implicit caller's host is chosen once per command. This counts
// choices in package cli; that one choice is exactly the driver calls
// [caller, server, snapshot] is package host's
// TestSelectExternalFocusUsesApprovedCallerAndNestedTmuxPrecedence. The two
// together are "the driver is read once"; neither alone is. The real
// discovery and probe behind the observation run only in the external-host
// pairs.
func TestImplicitCallerChoosesItsHostOnce(t *testing.T) {
	external := host.ExternalFocusSelection{Caller: &host.ExternalFocusCaller{PaneID: "fixture_1"}}
	claim := callerClaim{pane: ports.PaneRef{Server: "/fixture/socket", PaneID: "fixture_1"}}
	probe := core.EndpointProbe{State: core.EndpointProbeLive}
	unobserved := bindingFailure("PANE_NOT_FOUND", "fixture", 3)
	cleanup := bindingFailure("CLEANUP_ERROR", "Could not clean up the host driver. Inspect it before retrying.", 1)
	changed := bindingFailure("FOCUS_CHANGED", "fixture", 1)
	for _, tc := range []struct {
		name      string
		selection host.ExternalFocusSelection
		choice    *output.Failure
		// observed is what the observation half answers when reached.
		observed *output.Failure
		// refused is the failure of the choice itself; nothing follows it.
		refused  *output.Failure
		observes int
		claim    callerClaim
		probe    core.EndpointProbe
		failure  *output.Failure
		handled  bool
	}{
		{name: "external caller", selection: external, observes: 1, claim: claim, probe: probe, handled: true},
		{name: "external caller that cannot be observed", selection: external, observed: unobserved, observes: 1,
			failure: unobserved, handled: true},
		{name: "no locator, or tmux owns the caller"},
		{name: "choice that could not be stopped", choice: cleanup, refused: cleanup},
		{name: "another choice failure", choice: changed, failure: changed, handled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var chosen, observed int
			split := splitImplicitCaller(
				func(context.Context) (host.ExternalFocusSelection, *output.Failure) {
					chosen++
					return tc.selection, tc.choice
				},
				func(_ context.Context, selection host.ExternalFocusSelection) (callerClaim, core.EndpointProbe, *output.Failure, bool) {
					observed++
					if !reflect.DeepEqual(selection, tc.selection) {
						t.Errorf("observed in %+v, chosen %+v", selection, tc.selection)
					}
					if tc.observed != nil {
						return callerClaim{}, core.EndpointProbe{}, tc.observed, true
					}
					return claim, probe, nil, true
				})
			check := func(order string, gotClaim callerClaim, gotProbe core.EndpointProbe, failure *output.Failure, handled bool) {
				t.Helper()
				if chosen != 1 || observed != tc.observes {
					t.Fatalf("%s: chose %d times and observed %d, want 1 and %d", order, chosen, observed, tc.observes)
				}
				if !reflect.DeepEqual(gotClaim, tc.claim) || !reflect.DeepEqual(gotProbe, tc.probe) || failure != tc.failure || handled != tc.handled {
					t.Fatalf("%s: answer = %+v %+v %+v %t, want %+v %+v %+v %t", order,
						gotClaim, gotProbe, failure, handled, tc.claim, tc.probe, tc.failure, tc.handled)
				}
			}

			// Talk: the choice first, the kept observation later. The
			// observation must not choose again.
			observe, refused := split(t.Context())
			if refused != tc.refused || (observe == nil) != (tc.refused != nil) {
				t.Fatalf("choice = %v, %+v; want refusal %+v", observe != nil, refused, tc.refused)
			}
			if chosen != 1 || observed != 0 {
				t.Fatalf("the choice alone chose %d times and observed %d", chosen, observed)
			}
			if observe != nil {
				gotClaim, gotProbe, failure, handled := observe(t.Context())
				check("choice then observation", gotClaim, gotProbe, failure, handled)
			}

			// Every other command: both halves in one call, as
			// observeImplicitCaller composes them.
			chosen, observed = 0, 0
			gotClaim, gotProbe, failure, handled := composeImplicitCaller(split)(t.Context())
			if tc.refused != nil {
				if chosen != 1 || observed != 0 || failure != tc.refused || !handled {
					t.Fatalf("composition after a failed choice: chose %d, observed %d, %+v %t", chosen, observed, failure, handled)
				}
				return
			}
			check("composition", gotClaim, gotProbe, failure, handled)
		})
	}
}
