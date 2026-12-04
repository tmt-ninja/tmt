package host

import (
	"context"
	"errors"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// ResolvedExternalTarget is the pane an approved host's target text names on
// the server its driver reports (native host.rs Host::resolve_target).
type ResolvedExternalTarget struct {
	Socket string // Empty when the driver reports no running server.
	PaneID string // Empty when no pane has the target.
}

// TargetHost names the approved host whose declared target syntax matches
// text (native Host::for_target; approval refuses overlapping syntaxes).
func (a ExternalApprovals) TargetHost(text string) string {
	for _, approval := range a.records {
		if approval.reason != "" {
			continue
		}
		// The same grammar Targets registers for this approval snapshot.
		grammar, err := driverprotocol.GrammarFromCapabilities(&approval.caps)
		if err == nil && grammar.Name() == approval.record.Name && grammar.IsTarget(text) {
			return approval.record.Name
		}
	}
	return ""
}

// ResolveTarget resolves target text on the named host for a caller outside
// that host: one `server` call with no socket, then `resolve-target` on its
// socket, within one second (native host/external/caller.rs resolve_target).
// A driver that is not approved, lacks either op, or does not claim the
// syntax is ErrDriverUnavailable.
// NOT PORTED (CLI-24): a caller inside the external host, whose own socket
// native uses instead of the `server` call.
func (a ExternalApprovals) ResolveTarget(ctx context.Context, runner ports.Process, hostName, target string) (ResolvedExternalTarget, error) {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	driver, _, err := a.driverFor(ctx, runner, hostName)
	if err != nil {
		return ResolvedExternalTarget{}, err
	}
	if driver == nil || !driver.supports(driverprotocol.OpServer) ||
		!driver.supports(driverprotocol.OpResolveTarget) || !driver.grammar.IsTarget(target) {
		return ResolvedExternalTarget{}, ErrDriverUnavailable
	}
	server, err := callExternalDriver[driverprotocol.ServerRequest, driverprotocol.ServerResponse](
		ctx, driver, driverprotocol.ServerRequest{})
	if err != nil || server.Server == nil {
		return ResolvedExternalTarget{}, err
	}
	resolved := ResolvedExternalTarget{Socket: server.Server.Socket}
	answer, err := callExternalDriver[driverprotocol.ResolveTargetRequest, driverprotocol.ResolveTargetResponse](
		ctx, driver, driverprotocol.ResolveTargetRequest{Socket: resolved.Socket, Target: target})
	var refusal *driverprotocol.DriverError
	if errors.As(err, &refusal) && refusal.Code == driverprotocol.ErrorNotFound {
		return resolved, nil // The pane or its server is gone: as definite as null.
	}
	if err != nil {
		return ResolvedExternalTarget{}, err
	}
	if answer.PaneID != nil {
		resolved.PaneID = *answer.PaneID // The decoder checked the pane-ID grammar.
	}
	return resolved, nil
}
