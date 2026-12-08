package cli

import (
	"context"
	"errors"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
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
//     the server.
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
	// Native's message is TmuxError's Display. An error that is not a tmux
	// command failure (a process observation, for one) has no such text.
	failure := checkEndpointFailure()
	if text, ok := tmux.CommandDiagnostic(err); ok {
		failure = bindingFailure("RECONCILIATION_FAILED", text, 1)
	} else if text, ok := tmux.EvidenceDiagnostic(err); ok {
		// Rows that cannot be read: native's evidence sentence.
		failure = bindingFailure("RECONCILIATION_FAILED", text, 1)
	}
	failure.Suggestion = restoreServerAccess(server)
	return failure
}

func restoreServerAccess(server core.ServerEvidence) string {
	return fmt.Sprintf("Restore access to the %s server at '%s' and retry this command.", server.Host, server.Socket)
}

// tmuxSocketDenied is native binding_error.rs socket_failure.
func tmuxSocketDenied() *output.Failure {
	return bindingFailure("TMUX_PERMISSION_DENIED", "TMT cannot access the tmux socket. An agent sandbox may be blocking it: rerun this same command with the provider's escalation, or allow the socket. No pane input occurred.", 1)
}
