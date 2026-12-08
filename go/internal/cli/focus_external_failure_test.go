package cli

import (
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// Native's focus of a member on an external host returns the driver's own
// error as ActionError::Evidence (host/external/session.rs focus :805-807),
// which prints through endpoint_failure: RECONCILIATION_FAILED with the
// HostError's Display (focus_command.rs identity_failure :52-64,
// binding_error.rs :35-40). A host that cannot focus stays HOST_UNSUPPORTED.
func TestExternalFocusFailureIsTheDriversOwnText(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		code    string
		message string
	}{
		{"the driver's process failed", &host.DriverFailure{Driver: "fixture", Kind: host.DriverProcess, Command: "Timeout"},
			"RECONCILIATION_FAILED", "Driver fixture: External command failed: Timeout"},
		{"Core's evidence about the server", &host.DriverFailure{Driver: "fixture", Kind: host.DriverEvidence, Reason: "the server is no longer the one this command resolved"},
			"RECONCILIATION_FAILED", "Host driver fixture: the server is no longer the one this command resolved."},
		{"the host cannot focus", host.ErrExternalFocusUnsupported, "HOST_UNSUPPORTED", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var failure *output.Failure
			if !errors.As(error(asFailure(externalFocusReport(host.ExternalFocus{}, tc.err))), &failure) || failure.Code != tc.code ||
				tc.message != "" && failure.Message != tc.message || failure.Status != 1 {
				t.Fatalf("report = %+v, want %s %q", failure, tc.code, tc.message)
			}
			// The pane route's two driver calls (the target's resolution and
			// its discovery) print through the same function: native
			// resolve_servers and focus_external_pane map_err(endpoint_failure),
			// pane_presence binding_failure's Endpoint arm.
			if got := externalFocusDriverFailure(tc.err); got.Code != tc.code || tc.message != "" && got.Message != tc.message {
				t.Fatalf("pane route failure = %+v, want %s %q", got, tc.code, tc.message)
			}
		})
	}
}

func asFailure(report output.Report) error {
	if failure, ok := report.(*output.Failure); ok {
		return failure
	}
	return errors.New("not a failure")
}
