package cli

import (
	"context"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// externalTargetPresence is native binding::pane_presence for a target in an
// approved external host's syntax: the observed pane on its resolved server
// and, while it is active, the binding recorded there.
type externalTargetPresence struct {
	server core.ServerEvidence // Carries the host_servers ID.
	pane   host.ExternalPane
	active bindingEntry // Empty when no active binding names the pane.
}

// resolveExternalTarget is native target.rs resolve for a target in an
// approved external host's syntax: Host::for_target, resolve_servers and
// resolve_target, then binding::pane_presence (tmt-core
// binding/observation.rs:217-257). Presence snapshots the pane on the
// resolved server, keys that server by its observed incarnation through the
// host_servers record (storage/host_servers.rs host_server_id), and
// reconciles the binding recorded for this host, pane and server; it is
// named only while active. channel and talk share it.
// recordExternalServer keys the discovered server by its incarnation, as
// native external/session.rs resolve_server does through HostServerIds. A
// failed record is HostError::ServerIds, whose Display reaches the caller
// through binding_error.rs endpoint_failure (no suggestion for a target).
// Divergence for the final gap review (Ben decides): the inner text is Go
// storage's error, not native StorageError Display.
func recordExternalServer(ctx context.Context, recorder externalServerRecorder, name string,
	seen host.ExternalDiscovery,
) (core.ServerEvidence, *output.Failure) {
	serverID, err := recorder.HostServerID(ctx, storage.HostServerIncarnation{Host: name, SocketPath: seen.Socket,
		ServerPID: seen.Server.PID, ServerStartTime: seen.Server.StartIdentity}, uint64(wallClock{}.NowMs()))
	if err != nil {
		return core.ServerEvidence{}, bindingFailure("RECONCILIATION_FAILED", "Could not record the host server: "+err.Error(), 1)
	}
	return core.ServerEvidence{Host: name, ID: serverID, Socket: seen.Socket,
		PID: seen.Server.PID, StartTime: seen.Server.StartIdentity}, nil
}

func resolveExternalTarget(ctx context.Context, root home.Root, store ports.Store, approvals host.ExternalApprovals,
	name, target string,
) (externalTargetPresence, *output.Failure) {
	var presence externalTargetPresence
	runner := process.Runner{}
	resolved, err := approvals.ResolveTarget(ctx, runner, name, core.TargetText(target))
	if errors.Is(err, host.ErrDriverUnavailable) {
		// The recorded syntax outlives a drifted executable; native
		// resolve_servers then gets HostError::Unavailable (host.rs:422).
		return presence, bindingFailure("RECONCILIATION_FAILED", "Host driver "+name+" is not installed.", 1)
	}
	if err != nil {
		return presence, externalEndpointFailure(err, nil)
	}
	if resolved.PaneID == "" {
		return presence, bindingPaneMissing(target)
	}
	seen, err := host.DiscoverExternal(ctx, root, runner, name, resolved.Socket, resolved.PaneID)
	if err != nil {
		return presence, externalEndpointFailure(err, nil)
	}
	if seen.Source != "ok" || seen.Truncated || seen.Socket != resolved.Socket {
		return presence, checkEndpointFailure()
	}
	if len(seen.Candidates) != 1 || seen.Candidates[0].ID != resolved.PaneID {
		return presence, bindingPaneMissing(target)
	}
	recorder, ok := store.(externalServerRecorder)
	if !ok {
		return presence, checkEndpointFailure()
	}
	server, failure := recordExternalServer(ctx, recorder, name, seen)
	if failure != nil {
		return presence, failure
	}
	presence.server = server
	presence.pane = seen.Candidates[0]
	var entry bindingEntry
	err = store.Read(ctx, func(tx ports.StoreTx) error {
		bindings, err := tx.Bindings().List()
		if err != nil {
			return err
		}
		for _, binding := range bindings {
			if binding.Server.Host == name && binding.PaneID == resolved.PaneID && binding.Server.ID == server.ID {
				entry.binding = &binding
				entry.identity, err = tx.Identities().FindByID(binding.IdentityID)
				return err
			}
		}
		return nil
	})
	if err != nil {
		return presence, checkIdentityFailure(err)
	}
	if entry.identity == nil || entry.binding == nil {
		return presence, nil
	}
	// Native's snapshot keeps a returned pane whose process start could not
	// be sampled, so the reconcile never takes it for a lost one.
	probe, err := host.SnapshotExternalBinding(ctx, root, runner, *entry.binding)
	if err != nil {
		return presence, externalEndpointFailure(err, nil)
	}
	if probe.State == core.EndpointProbeUnknown {
		return presence, checkEndpointFailure()
	}
	reconciled, err := reconcileTargetEntry(ctx, root, store, entry, probe)
	if err != nil {
		return presence, checkIdentityFailure(err)
	}
	if reconciled.state == core.BindingActive && reconciled.entry.binding != nil {
		presence.active = reconciled.entry
	}
	return presence, nil
}

// reconcileTargetEntry is native binding/observation.rs reconcile_observed
// for a resolved target: in one write it re-reads the identity, applies the
// scoped probe of that binding's own pane only to the unchanged row or a row
// it shows active, and repairs that row like reconcile (touch when active,
// retire a lost temporary identity, detach a lost binding). A lost binding is
// answered as such but kept when the saved workspace could not take its name.
func reconcileTargetEntry(ctx context.Context, root home.Root, store ports.Store, observed bindingEntry, probe core.EndpointProbe) (reconciledBinding, error) {
	mode := listWithSupport
	if keepNamesOfLost(ctx, root, observed, probe) != nil {
		mode = listBoardSnapshot
	}
	var reconciled reconciledBinding
	err := store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		reconciled, err = reconcileListedBinding(tx, observed, probe, uint64(wallClock{}.NowMs()), mode)
		return err
	})
	return reconciled, err
}

// refreshExternalTargetPane is native target.rs refresh for a pane without an
// active binding: one scoped snapshot of that pane on the resolved server.
// The pane must still be there with the same server process, and the result
// fences the Pane route's input (native Host::send, external input_at).
func refreshExternalTargetPane(ctx context.Context, root home.Root, presence externalTargetPresence) (directTalkPane, *output.Failure) {
	server := presence.server
	seen, err := host.DiscoverExternal(ctx, root, process.Runner{}, server.Host, server.Socket, presence.pane.ID)
	if err != nil {
		return directTalkPane{}, externalEndpointFailure(err, &server)
	}
	if seen.Source != "ok" || seen.Truncated || seen.Socket != server.Socket ||
		seen.Server.PID != server.PID || seen.Server.StartIdentity != server.StartTime {
		return directTalkPane{}, checkEndpointFailure()
	}
	if len(seen.Candidates) != 1 || seen.Candidates[0].ID != presence.pane.ID {
		return directTalkPane{}, bindingFailure("PANE_NOT_FOUND", "Recipient pane disappeared before request preparation.", 3)
	}
	var pane directTalkPane
	pane.snapshot.Pane = ports.PaneRef{Server: server.Socket, PaneID: presence.pane.ID}
	pane.snapshot.Server = server
	pane.snapshot.ServerProcess = seen.Server
	pane.snapshot.Process = seen.Candidates[0].Process
	return pane, nil
}
