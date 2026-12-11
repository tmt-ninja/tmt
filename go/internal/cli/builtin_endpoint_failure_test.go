package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// A failed observation of a built-in member prints the host error's own
// text (native host.rs HostError Display :418-437). Resolved by name it is
// recipient_failure, with the server to restore (target.rs :171-197); for a
// pane target it is binding_failure, with no suggestion. An error that
// carries no cause of the host's keeps Go's sentence.
func TestBuiltInEndpointFailureIsTheHostErrorsText(t *testing.T) {
	server := core.ServerEvidence{Host: "pty", Socket: "/private/tmp/world/pty/pty_1.sock"}
	restore := "Restore access to the pty server at '/private/tmp/world/pty/pty_1.sock' and retry this command."
	goOnly := &output.Failure{Code: "RECONCILIATION_FAILED", Status: 1, Message: "Could not verify the recipient's built-in terminal endpoint."}
	for _, tc := range []struct {
		name   string
		err    error
		server *core.ServerEvidence
		want   output.Failure
	}{
		{"a reason, by name", &pty.HostFailure{Reason: "the supervisor incarnation changed"}, &server,
			output.Failure{Code: "RECONCILIATION_FAILED", Status: 1, Message: "Host driver pty: the supervisor incarnation changed.", Suggestion: restore}},
		{"a reason, pane target", &pty.HostFailure{Reason: "a relaunched launcher has not bound yet"}, nil,
			output.Failure{Code: "RECONCILIATION_FAILED", Status: 1, Message: "Host driver pty: a relaunched launcher has not bound yet."}},
		{"the connection, by name", &pty.HostFailure{IO: context.DeadlineExceeded}, &server,
			output.Failure{Code: "RECONCILIATION_FAILED", Status: 1, Message: "Built-in host: timed out", Suggestion: restore}},
		{"a failed process read", &pty.HostFailure{Process: &process.CommandFailure{Kind: "Timeout"}}, nil,
			output.Failure{Code: "RECONCILIATION_FAILED", Status: 1, Message: "External command failed: Timeout"}},
		{"no cause of the host's", pty.ErrTerminalUnverified, &server, *goOnly},
		{"another error", errors.New("fixture"), nil, *goOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := builtInEndpointFailure(tc.err, tc.server, goOnly)
			if got == nil || got.Code != tc.want.Code || got.Status != tc.want.Status || got.Message != tc.want.Message || got.Suggestion != tc.want.Suggestion {
				t.Fatalf("failure = %+v (suggestion %q), want %+v", got, got.Suggestion, tc.want)
			}
		})
	}
}
