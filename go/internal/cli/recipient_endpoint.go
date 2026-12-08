package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// recipientEndpointFailure is native target.rs recipient_failure (:171-197)
// for a recipient whose recorded server could not be observed: check and
// talk resolve a name through it. Three cases, in native's order.
//
//  1. An external host whose driver is unavailable or not approved.
//  2. A denied tmux socket: endpoint_failure alone, which is socket_failure
//     (binding_error.rs :35-38), with no suggestion to restore access.
//  3. Anything else: the host error's own text and the suggestion naming
//     the server. For tmux that is always TmuxError's Display.
//
// It is for an error only. A probe that answered without the pane is not an
// endpoint failure.
func recipientEndpointFailure(ctx context.Context, server core.ServerEvidence, err error) *output.Failure {
	if server.Host != "tmux" {
		if errors.Is(err, host.ErrDriverUnavailable) {
			return externalRecipientUnavailable(server.Host)
		}
		// externalEndpointFailure names the server only beside a driver's
		// own text; native adds the suggestion to every such error.
		failure := externalEndpointFailure(err, &server)
		failure.Suggestion = restoreServerAccess(server)
		return failure
	}
	if tmux.PaneLookupSocketPermissionDenied(ctx, server.Socket, err) {
		return tmuxSocketDenied()
	}
	// Native's message is TmuxError's Display. Rows that cannot be read are
	// native's evidence sentence; every other error of the observation,
	// the read of the pane processes included, is a tmux operation's
	// (tmux/binding.rs :288-291) and prints that sentence with its cause.
	failure := bindingFailure("RECONCILIATION_FAILED", tmux.OperationDiagnostic(err), 1)
	if text, ok := tmux.EvidenceDiagnostic(err); ok {
		failure = bindingFailure("RECONCILIATION_FAILED", text, 1)
	}
	failure.Suggestion = restoreServerAccess(server)
	return failure
}

// builtInEndpointFailure words a failed observation of a built-in member:
// the host error's own text (native HostError Display, host.rs :418-437)
// when the adapter carries the cause, with the server to restore for a
// recipient resolved by name (recipient_failure) and none for a pane target
// (binding_failure). An error with no cause of the host's is one of Go's own
// refusals, which native does not make, and keeps Go's sentence.
func builtInEndpointFailure(err error, server *core.ServerEvidence, goOnly *output.Failure) *output.Failure {
	var cause *pty.HostFailure
	if !errors.As(err, &cause) {
		return goOnly
	}
	failure := bindingFailure("RECONCILIATION_FAILED", cause.Error(), 1)
	if server != nil {
		failure.Suggestion = restoreServerAccess(*server)
	}
	return failure
}

func restoreServerAccess(server core.ServerEvidence) string {
	return fmt.Sprintf("Restore access to the %s server at '%s' and retry this command.", server.Host, server.Socket)
}

// tmuxSocketDenied is native binding_error.rs socket_failure.
func tmuxSocketDenied() *output.Failure {
	return bindingFailure("TMUX_PERMISSION_DENIED", "TMT cannot access the tmux socket. An agent sandbox may be blocking it: rerun this same command with the provider's escalation, or allow the socket. No pane input occurred.", 1)
}
