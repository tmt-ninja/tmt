package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type directTalkPane struct {
	snapshot  tmux.PaneSnapshot
	recipient *core.Identity
	binding   *core.Binding
}

func (app application) resolveDirectTalkPane(ctx context.Context, root home.Root, selector string, allowUnbound bool) (directTalkPane, *output.Failure) {
	var result directTalkPane
	if strings.HasPrefix(core.TargetText(selector), "pty_") {
		return app.resolveDirectPTYPane(ctx, root, selector, allowUnbound)
	}
	if app.caller.lookup == nil || app.tmux == nil {
		return result, bindingPaneMissing(selector)
	}
	tmuxEnv, _ := app.caller.lookup("TMUX")
	socket, pid, _, valid := parseTmuxClaim(tmuxEnv)
	if tmuxEnv != "" && !valid {
		return result, bindingPaneMissing(selector)
	}
	client, err := app.tmux()
	if err != nil {
		if errno := directCheckTmuxLookupErrno(os.Getenv("PATH"), err); errno != "" {
			return result, directCheckTmuxExecFailure(errno)
		}
		return result, directTalkEvidenceFailure()
	}
	var pane ports.PaneRef
	if tmuxEnv == "" {
		pane, pid, err = client.ResolveDefaultPaneWithPID(ctx, selector)
		socket = pane.Server
	} else {
		pane, err = client.ResolvePane(ctx, socket, selector)
	}
	if failure := paneLookupFailure(ctx, socket, selector, err); failure != nil {
		return result, failure
	}
	current, err := client.Discover(ctx, socket, pane.PaneID)
	if err != nil {
		return result, directTalkTmuxFailure(ctx, socket, err)
	}
	if current.Truncated || len(current.Candidates) > 1 {
		return result, directTalkEvidenceFailure()
	}
	if len(current.Candidates) == 0 {
		return result, directTalkPaneGone(pane.PaneID)
	}
	first := current.Candidates[0]
	if first.HasInvalidServerID() {
		return result, directTalkTmuxFailure(ctx, socket, tmux.ErrServerIdentityUnavailable)
	}
	if first.Pane != pane || first.Linked || first.Reason != "" || first.Server.PID != pid {
		return result, directTalkEvidenceFailure()
	}

	if first.Server.ID == "" {
		if !allowUnbound {
			result.snapshot = first
			return result, nil
		}
		id, err := client.EnsureServerID(ctx, socket)
		if err != nil {
			return result, directTalkTmuxFailure(ctx, socket, err)
		}
		observed, err := client.Discover(ctx, socket, pane.PaneID)
		if err != nil {
			return result, directTalkTmuxFailure(ctx, socket, err)
		}
		if observed.Truncated || len(observed.Candidates) > 1 {
			return result, directTalkEvidenceFailure()
		}
		if len(observed.Candidates) == 0 {
			return result, directTalkPaneGone(pane.PaneID)
		}
		first.Server.ID = id
		fresh := observed.Candidates[0]
		if fresh.HasInvalidServerID() {
			return result, directTalkTmuxFailure(ctx, socket, tmux.ErrServerIdentityUnavailable)
		}
		sameMarker := fresh.Marker == first.Marker || fresh.Marker != nil && first.Marker != nil && *fresh.Marker == *first.Marker
		if fresh.Pane != pane || fresh.Linked || fresh.Reason != "" || !sameMarker || fresh.Server != first.Server ||
			fresh.ServerProcess != first.ServerProcess || fresh.Process != first.Process {
			return result, directTalkEvidenceFailure()
		}
		first = fresh
	}
	result.snapshot = first
	read := func() error {
		result.binding, result.recipient = nil, nil
		return app.store.Read(ctx, func(tx ports.StoreTx) error {
			binding, err := tx.Bindings().FindByEndpoint(core.EndpointKey{
				Host: first.Server.Host, ServerID: first.Server.ID, PaneID: pane.PaneID,
			})
			if err != nil || binding == nil {
				return err
			}
			result.binding = binding
			result.recipient, err = tx.Identities().FindByID(binding.IdentityID)
			return err
		})
	}
	if err := read(); err != nil {
		return directTalkPane{}, talkFailure(err)
	}
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: first.Server, Panes: []core.PaneObservation{{
		ID: pane.PaneID, PID: first.Process.PID, Incarnation: &first.Process.StartIdentity, Marker: first.Marker,
	}}}
	if result.binding != nil {
		// Native target.rs resolve (:95-113) reaches binding::pane_presence,
		// which commits the pane's reconcile first: a lost binding is detached,
		// so the pane becomes an unbound raw target. A contested one stays.
		if err := reconcileCallerPane(ctx, app.store, callerClaim{pane: pane}, probe); err != nil {
			return directTalkPane{}, talkFailure(err)
		}
		if err := read(); err != nil {
			return directTalkPane{}, talkFailure(err)
		}
	}
	// Native pane_presence returns an ordinary pane when reconciliation
	// leaves no active binding, even if the pane still carries its old marker.
	if result.binding == nil {
		return result, nil
	}
	if result.recipient == nil {
		return directTalkPane{}, directTalkEvidenceFailure()
	}
	switch state, _ := core.EvaluateBinding(*result.recipient, result.binding, probe); state {
	case core.BindingActive:
	case core.BindingMarkerMismatch:
		return directTalkPane{}, contestedTalk(*result.recipient, *result.binding)
	default:
		return directTalkPane{}, directTalkEvidenceFailure()
	}
	return result, nil
}

func directTalkPaneGone(pane string) *output.Failure {
	// Native pane_presence after resolve_target (binding/observation.rs:217–234).
	return bindingFailure("PANE_NOT_FOUND", fmt.Sprintf("Pane '%s' was not found.", pane), 3)
}

func directTalkTmuxFailure(ctx context.Context, socket string, err error) *output.Failure {
	switch {
	case tmux.SocketPermissionDeniedOn(ctx, socket, err):
		return tmuxSocketPermissionFailure()
	case errors.Is(err, tmux.ErrServerIdentityUnavailable):
		return bindingFailure("RECONCILIATION_FAILED", "tmux server identity is unavailable.", 1)
	default:
		if text, ok := tmux.EvidenceDiagnostic(err); ok {
			return bindingFailure("RECONCILIATION_FAILED", text, 1)
		}
		if text, ok := tmux.CommandDiagnostic(err); ok {
			return bindingFailure("RECONCILIATION_FAILED", text, 1)
		}
		// Direct Talk's discovery and process checks have no equivalent
		// failure in native's ordinary snapshot.
		return directTalkEvidenceFailure()
	}
}

func directTalkEvidenceFailure() *output.Failure {
	return bindingFailure("RECONCILIATION_FAILED", "Could not verify the recipient's tmux endpoint.", 1)
}

// resolveDirectPTYPane is native target.rs::resolve with Host::for_target on
// the built-in host: a missing supervisor socket is a missing pane, a live
// bound member is addressed through its identity like a named target, and a
// live pane without an active binding takes the Pane route.
func (app application) resolveDirectPTYPane(ctx context.Context, root home.Root, selector string, allowUnbound bool) (directTalkPane, *output.Failure) {
	pane := core.TargetText(selector)
	var result directTalkPane
	socket := filepath.Join(root.Dir, "pty", pane+".sock")
	result.snapshot.Pane = ports.PaneRef{Server: socket, PaneID: pane}
	if _, err := os.Lstat(socket); errors.Is(err, fs.ErrNotExist) {
		return result, bindingPaneMissing(selector)
	} else if err != nil {
		// Native host/pty.rs socket_path_exists (:468-474): any other
		// failure of the look is HostError::Pty, worded by endpoint_failure.
		return result, bindingFailure("RECONCILIATION_FAILED", pty.HostErrorText(err), 1)
	}
	var entry bindingEntry
	if err := app.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		entry, err = readPTYBindingEntry(tx, pane)
		return err
	}); err != nil {
		var failure *output.Failure
		if errors.As(err, &failure) {
			return result, failure
		}
		return result, talkFailure(err)
	}
	if entry.binding == nil || entry.identity == nil {
		return app.unboundPTYPane(ctx, root, selector, result, allowUnbound)
	}
	state, err := pty.ReadTerminalState(ctx, root, *entry.identity, *entry.binding)
	if err != nil {
		return result, builtInEndpointFailure(err, nil, directPTYEvidenceFailure())
	}
	// A kept terminal stays present after its program ends; delivery then
	// refuses with the member's state, as native does.
	if state.Ended == nil && !state.Shell {
		if live, _ := core.EvaluateBinding(*entry.identity, entry.binding, state.Probe); live != core.BindingActive {
			return result, directPTYEvidenceFailure()
		}
	}
	result.recipient, result.binding = entry.identity, entry.binding
	return result, nil
}

// unboundPTYPane records the observed supervisor under its host_servers ID
// (native host/pty.rs resolve) for the request's Pane route.
func (app application) unboundPTYPane(ctx context.Context, root home.Root, selector string, result directTalkPane, allowUnbound bool) (directTalkPane, *output.Failure) {
	evidence, err := pty.ObservePane(ctx, root, result.snapshot.Pane.PaneID)
	if errors.Is(err, pty.ErrPaneNotFound) {
		return result, bindingPaneMissing(selector)
	}
	if err != nil {
		return result, builtInEndpointFailure(err, nil, directPTYEvidenceFailure())
	}
	result.snapshot.Server = core.ServerEvidence{Host: "pty", Socket: evidence.Socket,
		PID: evidence.Supervisor.PID, StartTime: evidence.Supervisor.StartIdentity}
	result.snapshot.ServerProcess, result.snapshot.Process, result.snapshot.Marker = evidence.Supervisor, evidence.Pane, evidence.Marker
	if !allowUnbound {
		return result, nil
	}
	recorder, ok := app.store.(externalServerRecorder)
	if !ok {
		return result, directPTYEvidenceFailure()
	}
	id, failure := recordUnboundPTYServer(ctx, recorder, result.snapshot.Server)
	if failure != nil {
		return result, failure
	}
	result.snapshot.Server.ID = id
	return result, nil
}

func recordUnboundPTYServer(ctx context.Context, recorder externalServerRecorder, server core.ServerEvidence) (string, *output.Failure) {
	id, err := recorder.HostServerID(ctx, storage.HostServerIncarnation{Host: "pty", SocketPath: server.Socket,
		ServerPID: server.PID, ServerStartTime: server.StartTime}, uint64(wallClock{}.NowMs()))
	// Native host.rs :433 and host/pty.rs :518-526 distinguish a
	// StorageError from a successful record that returned an invalid UUID.
	if err != nil {
		return "", bindingFailure("RECONCILIATION_FAILED", "Could not record the host server: "+storage.HostServerRecordDiagnostic(err), 1)
	}
	if !core.ValidUUID(id) {
		return "", bindingFailure("RECONCILIATION_FAILED", "Host driver pty: the server UUID is invalid.", 1)
	}
	return id, nil
}

func directPTYEvidenceFailure() *output.Failure {
	return bindingFailure("RECONCILIATION_FAILED", "Could not verify the recipient's built-in terminal endpoint.", 1)
}
