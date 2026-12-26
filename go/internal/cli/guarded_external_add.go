package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/driverprotocol"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type guardedExternalTarget struct {
	endpoint    *host.ExternalAdoption
	observation discoveryCandidate
}

type externalServerRecorder interface {
	HostServerID(context.Context, storage.HostServerIncarnation, uint64) (string, error)
}

func (b bindingCLI) guardedExternalCandidate(ctx context.Context, root home.Root, approvals host.ExternalApprovals, pane, socket, expect string) (*guardedExternalTarget, *output.Failure) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	endpoint, err := approvals.OpenAdoption(ctx, process.Runner{}, pane)
	if err != nil {
		return nil, guardedDriverFailure(err)
	}
	if endpoint == nil {
		return nil, bindingFailure("USAGE_ERROR", "Guarded add requires an exact pane ID of tmux or an approved host driver.", 1)
	}
	result, failure := observeGuardedExternal(ctx, endpoint, socket, pane)
	if failure != nil {
		return nil, failure
	}
	page, err := storage.ReadExternalDiscovery(ctx, root, result.fence.server)
	if err != nil {
		return nil, guardedDriverFailure(err)
	}
	if page.ServerID != nil {
		result.fence.server.ID = *page.ServerID
	}
	// A host can give the same ID to the shell that it starts there again.
	page.Entries = slices.DeleteFunc(page.Entries, func(owner storage.DiscoveryEntry) bool {
		return owner.Binding.PaneID == pane && !sameServerRun(owner.Binding.Server, result.fence.server) && recordedAlive(ctx, owner.Binding) == 0
	})
	if ctx.Err() != nil || !guardedDiscoveryMatches(page, result, expect) {
		return nil, guardedHostPaneChanged(endpoint.Name())
	}
	return &guardedExternalTarget{endpoint, result}, nil
}

func observeGuardedExternal(ctx context.Context, endpoint *host.ExternalAdoption, socket, pane string) (discoveryCandidate, *output.Failure) {
	observation, err := endpoint.Discover(ctx, socket)
	if err != nil {
		return discoveryCandidate{}, guardedDriverFailure(err)
	}
	if observation.Source != "ok" || observation.Truncated || len(observation.Candidates) != 1 ||
		observation.Candidates[0].ID != pane || observation.Candidates[0].Reason != "" {
		return discoveryCandidate{}, guardedHostPaneChanged(endpoint.Name())
	}
	row := observation.Candidates[0]
	server := core.ServerEvidence{Host: observation.Host, Socket: observation.Socket,
		PID: observation.Server.PID, StartTime: observation.Server.StartIdentity}
	return discoveryCandidate{
		row: discoveryRow{Host: observation.Host, Pane: row.ID, Target: row.Target,
			Display: discoveryDisplay{Command: row.Command, CWD: row.CWD, Truncated: row.TextTruncated, AgentName: row.AgentName}},
		fence: discoveryFence{server, observation.Server, row.Process, row.Marker},
	}, nil
}

func (b bindingCLI) bindGuardedExternal(ctx context.Context, target guardedExternalTarget, selected bindingSelection, expect string) (bindingEntry, bool, bool, *output.Failure) {
	pane, server := target.observation.row.Pane, target.observation.fence.server
	return b.bindExternal(ctx, target, selected, func(current discoveryCandidate) bool {
		return discoveryDigest(current.fence, pane, discoveryDriver(current.row.Display.Command)) == expect
	}, server.Socket)
}

// bindExternal is the one external-host bind: it verifies the observed
// server, keys it in host_servers, applies the owner rules, reserves and
// publishes through the adoption's CAS, and rechecks the pane between the
// steps with unchanged, which guarded add answers with its digest and plain
// add with the observed fence.
func (b bindingCLI) bindExternal(ctx context.Context, target guardedExternalTarget, selected bindingSelection,
	unchanged func(discoveryCandidate) bool, socket string,
) (bindingEntry, bool, bool, *output.Failure) {
	recorder, ok := b.store.(externalServerRecorder)
	if !ok {
		return bindingEntry{}, false, false, bindingUnverified()
	}
	pane, fence := target.observation.row.Pane, target.observation.fence
	server := fence.server
	endpoint := target.endpoint
	recheck := func() *output.Failure {
		current, failure := observeGuardedExternal(ctx, endpoint, socket, pane)
		if failure != nil {
			return failure
		}
		if !unchanged(current) {
			return guardedHostPaneChanged(server.Host)
		}
		return nil
	}
	if err := endpoint.VerifyServer(ctx, server); err != nil {
		if errors.Is(err, host.ErrExternalFocusChanged) || errors.Is(err, host.ErrExternalFocusUnsupported) {
			return bindingEntry{}, false, false, guardedHostPaneChanged(server.Host)
		}
		return bindingEntry{}, false, false, guardedDriverFailure(err)
	}
	id, err := recorder.HostServerID(ctx, storage.HostServerIncarnation{Host: server.Host, SocketPath: server.Socket,
		ServerPID: server.PID, ServerStartTime: server.StartTime}, b.now())
	if err != nil {
		return bindingEntry{}, false, false, guardedDriverFailure(err)
	}
	if !core.ValidUUID(id) || server.ID != "" && id != server.ID {
		return bindingEntry{}, false, false, guardedHostPaneChanged(server.Host)
	}
	server.ID, target.observation.fence.server.ID = id, id
	if failure := recheck(); failure != nil {
		return bindingEntry{}, false, false, failure
	}
	selected.destination = core.EndpointKey{Host: server.Host, ServerID: server.ID, PaneID: pane}
	if fence.marker != nil && selected.reconcileSavedName {
		held := core.PaneObservation{ID: pane, PID: fence.process.PID, Marker: fence.marker}
		if failure := b.refuseHeldPane(ctx, selected.destination, server, held, false, false); failure != nil {
			return bindingEntry{}, false, false, failure
		}
	}
	// Native bind_with_origin: reconcile_before_bind for a plain add's name
	// (guarded add never sets reconcileSavedName).
	selected, err = b.reconcileNamedBeforeBind(ctx, selected)
	if err != nil {
		return bindingEntry{}, false, false, bindingRejected(err)
	}
	if fence.marker != nil && selected.reconcileSavedName {
		// Native observe_for_binding: a plain add may claim an orphan marker.
		key := core.EndpointKey{Host: server.Host, ServerID: server.ID, PaneID: pane}
		var occupant *core.Binding
		var owned bool
		var published *core.BindingReservation
		err := b.store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			if occupant, err = tx.Bindings().FindByEndpoint(key); err != nil || occupant != nil {
				return err
			}
			if owned, err = tx.Bindings().BindingExists(fence.marker.BindingID); err != nil || !owned {
				return err
			}
			published, err = tx.Bindings().FindReservationByEndpoint(key)
			return err
		})
		if err != nil {
			return bindingEntry{}, false, false, bindingRejected(err)
		}
		if occupant == nil {
			orphan, failure := b.orphanRecovery(ctx, *fence.marker, server, owned, published)
			if failure != nil {
				return bindingEntry{}, false, false, failure
			}
			selected.orphan = orphan
		}
	}
	selected.markerRead = true
	existing, occupied, failure := b.guardedOwner(ctx, target.observation, selected)
	if failure != nil {
		if failure.Code == "PANE_ALREADY_BOUND" {
			failure = b.settleCreation(ctx, selected, failure)
		}
		return bindingEntry{}, false, false, failure
	}
	if failure := recheck(); failure != nil {
		return bindingEntry{}, false, false, failure
	}
	binding := core.Binding{ID: core.BindingID(talkUUID()), Server: server, PaneID: pane,
		PanePID: fence.process.PID, PaneIncarnation: &fence.process.StartIdentity}
	if occupied {
		entry, failure := b.reuseBinding(ctx, existing, selected, binding.EndpointKey(), false)
		return entry, true, true, failure
	}
	identity, reservation, _, failure := b.reserveBinding(ctx, selected, existing, binding)
	if failure != nil {
		return bindingEntry{}, false, true, failure
	}
	selected = selected.reserved(identity)
	publication := bindingPublication{endpoint.PublishBinding, endpoint.ProbeBinding, endpoint.ClearBinding}
	if orphan := selected.orphan; orphan != nil {
		publication.publish = func(ctx context.Context, binding core.Binding, identity core.Identity) (bool, error) {
			return endpoint.PublishBindingReplacingOrphan(ctx, binding, identity, orphan.marker)
		}
	}
	entry, failure := b.publishGuardedReservation(ctx, *identity, reservation, existing.binding, selected, publication, recheck)
	return entry, false, true, failure
}

func (b bindingCLI) guardedRecordedProbe(ctx context.Context, binding core.Binding) core.EndpointProbe {
	if binding.Server.Host == "tmux" || binding.Server.Host == "pty" {
		return b.probePriorBinding(ctx, b.root, binding) // No driver answers for these.
	}
	// A returned pane whose process start could not be sampled is kept, as
	// native's observation keeps it: read as lost, a saved name would be
	// bound to another pane while its own pane is there.
	// A server that ended is told from one that cannot be read.
	probe, err := host.ProbeExternalRecipient(ctx, b.root, process.Runner{}, binding)
	if err != nil {
		return core.EndpointProbe{}
	}
	return probe
}

func guardedDriverFailure(err error) *output.Failure {
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return bindingFailure("CLEANUP_ERROR", err.Error(), 1)
	}
	return bindingFailure("RECONCILIATION_FAILED", err.Error(), 1)
}

type guardedAddSuccess struct {
	bindingReport
	diagnostic string
	hint       string
}

func (r guardedAddSuccess) HumanDiagnostic(w io.Writer) error {
	if r.diagnostic == "" {
		return nil
	}
	file, _ := w.(*os.File)
	return clistyle.WriteWarning(w, clistyle.DiagnosticTerminal(file, nil), r.diagnostic, r.hint)
}

// agentNameDocument is the agentName member of a bind's document, in
// native agent_name_json's order (binding_command/presentation.rs :923-942).
// Native always writes name and message for a refusal; they are never empty
// there (the name asked and the host's error text), so omitempty drops none.
type agentNameDocument struct {
	Status  string `json:"status"`
	Name    string `json:"name,omitempty"`
	Message string `json:"message,omitempty"`
}

func agentNameMember(status, name, message string) *agentNameDocument {
	return &agentNameDocument{Status: status, Name: name, Message: message}
}

type guardedAgentNaming struct {
	agentName  *agentNameDocument
	warnings   []map[string]string
	diagnostic string
	hint       string
}

func guardedNameExternalAgent(ctx context.Context, endpoint *host.ExternalAdoption, binding core.Binding, identity core.Identity) (guardedAgentNaming, *output.Failure) {
	set, err := endpoint.NameAgent(ctx, binding, identity)
	name := string(identity.Name)
	if err == nil {
		if set {
			return guardedAgentNaming{agentName: agentNameMember("set", name, "")}, nil
		}
		return guardedAgentNaming{agentName: agentNameMember("not_linked", "", "")}, nil
	}
	if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
		return guardedAgentNaming{}, bindingFailure("CLEANUP_ERROR", "Could not clean up cosmetic operation resources. Effects may already have occurred.", 1)
	}
	code := "AGENT_NAME_UNCONFIRMED"
	message := err.Error()
	word := core.CommandWord(name)
	var refusal *driverprotocol.DriverError
	if errors.As(err, &refusal) {
		message = fmt.Sprintf("Host driver %s: %s", endpoint.Name(), refusal.Message)
		switch refusal.Code {
		case driverprotocol.ErrorRefused:
			what := fmt.Sprintf("The agent name %s was not set: %s. The binding stays.", word, message)
			return guardedAgentNaming{agentName: agentNameMember("refused", name, message),
				diagnostic: what, hint: "Choose a name the host takes: " + flavor.Binary + " mv " + word + " <name>"}, nil
		case driverprotocol.ErrorNoAgent, driverprotocol.ErrorNotReady:
			code = "AGENT_NAME_NO_AGENT"
			if refusal.Code == driverprotocol.ErrorNotReady {
				code = "AGENT_NAME_NOT_READY"
			}
			what := fmt.Sprintf("No agent to name yet: %s. The binding stays.", message)
			return guardedAgentNaming{warnings: []map[string]string{{"code": code, "message": what}},
				diagnostic: what, hint: "When the agent runs, in its pane run: " + flavor.Binary + " this " + word}, nil
		}
	}
	what := fmt.Sprintf("TMT could not confirm the agent name %s: %s. The host may or may not have set it; the ls command shows the agent name the host reports. The binding stays.", word, message)
	return guardedAgentNaming{warnings: []map[string]string{{"code": code, "message": what}},
		diagnostic: what, hint: "To retry setting the agent name, in the agent's pane run: " + flavor.Binary + " this " + word}, nil
}
