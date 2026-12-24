package cli

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native target.rs recipient_failure (:171-197). The tmux errors come from
// the real client over a runner that starts nothing.
func TestRecipientEndpointFailureIsNativeRecipientFailure(t *testing.T) {
	const socket = "/private/tmp/go-recipient-endpoint.sock"
	probeError := func(reply ports.Bounded, failure error) error {
		t.Helper()
		client := tmux.Client{Path: "/usr/bin/false", Process: checkPaneLookupRunner(
			func(context.Context, ports.ProcessSpec) (ports.Bounded, error) { return reply, failure })}
		_, err := client.ProbeBinding(t.Context(), ports.PaneRef{Server: socket, PaneID: "%7"})
		if err == nil {
			t.Fatal("the probe answered")
		}
		return err
	}
	server := core.ServerEvidence{Host: "tmux", Socket: socket}
	restore := "Restore access to the tmux server at '" + socket + "' and retry this command."
	external := core.ServerEvidence{Host: "fixture", Socket: "/private/tmp/fixture.sock"}
	for _, tc := range []struct {
		name   string
		server core.ServerEvidence
		err    error
		want   *output.Failure
	}{
		// :176-190 an external host whose driver is unavailable.
		{"external driver unavailable", external, host.ErrDriverUnavailable, &output.Failure{Code: "RECONCILIATION_FAILED", Status: 1,
			Message:    "Host driver 'fixture' is unavailable or not approved. No pane input occurred.",
			Suggestion: "Run " + flavor.Binary + " approve to review what waits for you, or " + flavor.Binary + " driver install <driver-path> for a driver that it does not list, then retry this command."}},
		// :194-198 the host error's own text and the server to restore.
		{"tmux exit", server, probeError(ports.Bounded{ExitCode: 1, Stderr: []byte("no server running on " + socket)}, nil),
			&output.Failure{Code: "RECONCILIATION_FAILED", Status: 1,
				Message: "Could not execute tmux operation (tmux exit 1).", Suggestion: restore}},
		{"tmux deadline", server, probeError(ports.Bounded{}, context.DeadlineExceeded),
			&output.Failure{Code: "RECONCILIATION_FAILED", Status: 1,
				Message: "Could not execute tmux operation (ETIMEDOUT).", Suggestion: restore}},
		// An error that is not a tmux command's own: the read of the pane
		// processes after the listing. Native builds it as
		// TmuxError::command(Evidence, error) (tmux/binding.rs :288-291),
		// so it prints the operation sentence with the cause's class, never
		// a sentence of Go's.
		{"process read past its deadline", server, context.DeadlineExceeded, &output.Failure{Code: "RECONCILIATION_FAILED", Status: 1,
			Message: "Could not execute tmux operation (ETIMEDOUT).", Suggestion: restore}},
		{"process read over its bound", server, process.ErrOutputLimit, &output.Failure{Code: "RECONCILIATION_FAILED", Status: 1,
			Message: "Could not execute tmux operation (ENOBUFS).", Suggestion: restore}},
		{"process read failed", server, errors.New("fixture process read"), &output.Failure{Code: "RECONCILIATION_FAILED", Status: 1,
			Message: "Could not execute tmux operation.", Suggestion: restore}},
		// A failed read of the process starts after the driver's snapshot
		// is the driver's own failure in native (host/external/session.rs
		// :524-525): its Display, with the server to restore.
		{"external process read", external, &host.DriverFailure{Driver: "fixture", Kind: host.DriverProcess, Command: "Timeout"},
			&output.Failure{Code: "RECONCILIATION_FAILED", Status: 1,
				Message:    "Driver fixture: External command failed: Timeout",
				Suggestion: "Restore access to the fixture server at '/private/tmp/fixture.sock' and retry this command."}},
		// Go's own sentence, in no native source: an external error that is
		// not a driver's (a pane outside the requested scope; open in
		// PORTING, the endpoint sentence).
		{"external endpoint", external, errors.New("driver failed"), &output.Failure{Code: "RECONCILIATION_FAILED", Status: 1,
			Message:    "Could not verify the recipient's tmux endpoint.",
			Suggestion: "Restore access to the fixture server at '/private/tmp/fixture.sock' and retry this command."}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := recipientEndpointFailure(t.Context(), tc.server, tc.err); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("failure = %+v, want %+v", got, tc.want)
			}
		})
	}
}
