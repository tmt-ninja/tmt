//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"reflect"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const bindingLeaseMs = 10_000

type bindingSelection struct {
	// markerRead is set by a caller that read the target pane's marker in
	// the target's own observation and refuses any marker it has no orphan
	// claim for: then a nil orphan means the pane carries no marker. The
	// tmux bind and the guarded adds do; the remembered bind and the
	// built-in run do not.
	markerRead bool
	// createdSaved is set when --save created the named identity before the
	// bind (native create_or_resolve in bind_with_origin).
	createdSaved       bool
	name               core.ValidatedName
	id                 core.IdentityID
	save               bool
	autoNamed          bool
	renameAuto         bool
	reconcileSavedName bool
	savedNameEntry     *bindingEntry
	resume             *core.ResumeSnapshot
	freshResume        *core.ResumeSnapshot
	rememberedStart    *core.ResumeSnapshot
	resumePlan         core.ResumePlan
	frozen             *tmux.PaneSnapshot
	guardedName        bool
	explicitLegacy     bool
	orphan             *orphanBindingRecovery
	// moving is native move_identity (binding/operations.rs:262): the old
	// agent incarnation a verified stop ended, whose binding may still be
	// active on another pane and is replaced by this one.
	moving *replacedAgent
	// Named bind callers opt in to pre-bind temporary lifetime transitions.
	reconcileTemporaryName bool
	// destination is the pane being bound: a member's contested binding gives
	// way only to a new one in the same pane.
	destination core.EndpointKey
}

type orphanBindingRecovery struct {
	marker core.BindingMarker
	stale  *core.BindingReservation
}

func (b bindingCLI) bindCommand(ctx context.Context, inv invocation) output.Report {
	selection := bindingSelection{save: inv.has("save"), renameAuto: inv.path[0] == "name"}
	var ref ports.PaneRef
	var caller callerClaim
	var rawName string
	var externalTarget host.ResolvedExternalTarget
	var externalHost string
	approvals := host.ReadExternalApprovals(b.root)
	if selection.renameAuto && (b.externalCaller != nil || b.ptyCaller != nil) {
		rawName = inv.operands[0]
	} else if selection.renameAuto {
		claim, failure := b.callerClaim(ctx)
		if failure != nil {
			return failure
		}
		ref, caller, rawName = claim.pane, claim, inv.operands[0]
	} else {
		if len(inv.operands) < 2 {
			return bindingFailure("USAGE_ERROR", "Provide an explicit pane and name.", 1)
		}
		target := inv.operands[0]
		rawName = inv.operands[1]
		if !b.targets.IsPaneTarget(target) && b.targets.IsPaneTarget(rawName) {
			failure := bindingFailure("LEGACY_ADD_ORDER", "The v4 add argument order is no longer supported.", 1)
			// Native binding_command.rs:192 formats both words as typed.
			failure.Suggestion = fmt.Sprintf("Use: "+flavor.Binary+" add %s %s", rawName, target)
			return failure
		}
		if name := approvals.TargetHost(core.TargetText(target)); name != "" {
			// Native preflight: Host::for_target(pane).resolve_target.
			var failure *output.Failure
			externalHost = name
			externalTarget, failure = resolveExternalBindingTarget(ctx, approvals, name, target)
			if failure != nil {
				return failure
			}
		} else {
			var failure *output.Failure
			ref, failure = b.resolve(ctx, inv.options["socket"], target)
			if failure != nil {
				return failure
			}
		}
	}
	enabled, failure := bindingBadgeSetting(b.root)
	if failure != nil {
		return failure
	}
	name, err := b.targets.ValidateName(rawName)
	if err != nil {
		return bindingRejected(err)
	}
	selection.name = name
	// Only ordinary, user-directed add and name can claim legacy metadata.
	// Guarded add is dispatched before bindCommand. Run, resume, restore and
	// marked use the default refusal below.
	selection.reconcileSavedName = inv.path[0] == "add" && !inv.has("expect")
	selection.reconcileTemporaryName = selection.reconcileSavedName
	selection.explicitLegacy = selection.reconcileSavedName || inv.path[0] == "name"
	return withIdentityStoreError(ctx, b.root, b.store, b.openIdentityFailure, func(store ports.Store) output.Report {
		b.store = store
		if selection.renameAuto && b.ptyCaller != nil {
			// Native name on the built-in host: the caller's member pane
			// binds through its supervisor's publication.
			if owner := b.renamedHere(ctx, name); owner != "" {
				if b.agentInKeptShell() {
					// The agent comes in under the member's own name first: a
					// refusal then leaves everything as it was.
					if _, failure := b.takeIn(ctx, owner, selection); failure != nil {
						return failure
					}
					if failure, failed := b.rename(ctx, string(owner), rawName, enabled).(*output.Failure); failed && failure != nil {
						return failure
					}
					entry, err := b.findEntry(ctx, string(owner))
					if err != nil || entry.identity == nil || entry.binding == nil {
						return bindingUnverified()
					}
					return builtInNamed(entry)
				}
				renamed := b.rename(ctx, string(owner), rawName, enabled)
				if failure, failed := renamed.(*output.Failure); failed && failure != nil || !selection.save {
					return renamed
				}
				// --save goes on under the new name.
			}
			entry, failure := b.bindPTY(ctx, b.root, *b.ptyCaller, selection)
			if failure != nil {
				return failure
			}
			return builtInNamed(entry)
		}
		if selection.renameAuto && b.externalCaller != nil {
			entry, failure := b.bindExternalCaller(ctx, b.root, b.externalCaller, selection)
			if failure != nil {
				return failure
			}
			endpoint, err := approvals.OpenAdoption(ctx, process.Runner{}, entry.binding.PaneID)
			if err != nil || endpoint == nil {
				return bindingFailure("CLEANUP_ERROR", "Could not clean up cosmetic operation resources. Effects may already have occurred.", 1)
			}
			return b.externalBoundReport(ctx, entry, endpoint)
		}
		if externalTarget.PaneID != "" {
			entry, endpoint, failure := b.bindExternalTarget(ctx, approvals, externalHost, externalTarget, selection)
			if failure != nil {
				return failure
			}
			return b.externalBoundReport(ctx, entry, endpoint)
		}
		entry, failure := b.bind(ctx, ref, caller, selection)
		if failure != nil {
			return failure
		}
		report := bindingSuccess(entry)
		report.badge.enabled = &enabled
		return report
	})
}

// agentInKeptShell: the caller is an agent that a person started by hand in the
// shell of a kept terminal, and its provider names the conversation.
func (b bindingCLI) agentInKeptShell() bool {
	if !b.ptyCaller.Shell {
		return false
	}
	session, _ := callerSessionCoordinates(b.lookup)
	return session != nil
}

// takeIn binds the caller's own terminal to its member under its own name.
func (b bindingCLI) takeIn(ctx context.Context, owner core.IdentityID, selection bindingSelection) (bindingEntry, *output.Failure) {
	current, err := b.findEntry(ctx, string(owner))
	if err != nil || current.identity == nil {
		return bindingEntry{}, bindingUnverified()
	}
	selection.name, err = core.ValidateExistingName(string(current.identity.Name))
	if err != nil {
		return bindingEntry{}, bindingUnverified()
	}
	return b.bindPTY(ctx, b.root, *b.ptyCaller, selection)
}

// builtInNamed reports a bind on the built-in host.
func builtInNamed(entry bindingEntry) output.Report {
	// Native name_bound_agent asks every non-tmux host to name the
	// agent; the built-in host has no agent names (not_linked).
	// The completion then inserts session after agentName, and its
	// warning after session (eb41d40f64, binding_command.rs:953-971).
	report := bindingSuccess(entry)
	report.badge = nil
	report.complete = builtInNameDocument(entry)
	report.document = report.complete(bindCompletion{})
	return report
}

// renamedHere is the member that a new name in its own built-in terminal
// renames: the terminal proves which one, and nobody has the name yet.
func (b bindingCLI) renamedHere(ctx context.Context, name core.ValidatedName) core.IdentityID {
	marker := b.ptyCaller.Marker
	if marker == nil {
		return ""
	}
	var owner core.IdentityID
	if err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		taken, err := core.ResolveIdentity(tx.Identities(), string(name.DisplayName()))
		if err != nil || taken != nil {
			return err
		}
		entry, err := readBindingEntry(tx, string(marker.IdentityID), b.targets)
		if err == nil && entry.identity != nil && entry.binding != nil && sameMarkedBinding(*entry.binding, *entry.identity, *marker) {
			owner = entry.identity.ID
		}
		return err
	}); err != nil {
		return ""
	}
	return owner
}

// sameMarkedBinding: the terminal's marker names this binding of this member.
// The name is no part of it, for a rename does not reach the marker.
func sameMarkedBinding(binding core.Binding, identity core.Identity, marker core.BindingMarker) bool {
	marker.Name, marker.CanonicalName = identity.Name, identity.CanonicalName
	return reflect.DeepEqual(binding.Marker(identity), marker)
}

// externalBoundReport is native's Bound presentation on an approved
// external host, for an explicit target or the caller's own pane.
func (b bindingCLI) externalBoundReport(ctx context.Context, entry bindingEntry, endpoint *host.ExternalAdoption) output.Report {
	// Native applies Bound cosmetics before naming the agent.
	if _, err := host.RefreshExternalMarkerName(ctx, b.root, process.Runner{}, *entry.binding, *entry.identity); err != nil {
		return bindingFailure("CLEANUP_ERROR", "Could not clean up cosmetic operation resources. Effects may already have occurred.", 1)
	}
	names, failure := guardedNameExternalAgent(ctx, endpoint, *entry.binding, *entry.identity)
	if failure != nil {
		return failure
	}
	report := bindingSuccess(entry)
	report.badge = nil
	report.complete = func(completion bindCompletion) any {
		return externalBoundDocument(boundIdentityJSON(entry.identity, entry.binding.PaneID), names, completion)
	}
	report.document = report.complete(bindCompletion{})
	return guardedAddSuccess{report, names.diagnostic, names.hint}
}

// externalBoundDocument is native binding_command.rs Bound json (:953-972):
// the bound members, then what the agent-name step adds (presentation.rs
// add_agent_name :907-915: its member, or its warning as a new warnings
// array), then session, then the session's own warning, which joins an
// existing warnings array in place or starts one after session. So warnings
// stands before session only when the agent name put it there.
func externalBoundDocument(bound boundIdentityDocument, names guardedAgentNaming, completion bindCompletion) any {
	var warnings []any
	for _, warning := range names.warnings {
		warnings = append(warnings, warning)
	}
	if warning := completion.jsonWarning(); warning != nil {
		warnings = append(warnings, warning)
	}
	if len(names.warnings) != 0 {
		return struct {
			boundIdentityDocument
			AgentName *agentNameDocument   `json:"agentName,omitempty"`
			Warnings  []any                `json:"warnings,omitempty"`
			Session   bindingCallerSession `json:"session"`
		}{bound, names.agentName, warnings, completion.document()}
	}
	return struct {
		boundIdentityDocument
		AgentName *agentNameDocument   `json:"agentName,omitempty"`
		Session   bindingCallerSession `json:"session"`
		Warnings  []any                `json:"warnings,omitempty"`
	}{bound, names.agentName, completion.document(), warnings}
}

// Resolve the external pane in preflight before reading binding settings.
func resolveExternalBindingTarget(ctx context.Context, approvals host.ExternalApprovals, name, target string) (host.ResolvedExternalTarget, *output.Failure) {
	resolved, err := approvals.ResolveTarget(ctx, process.Runner{}, name, core.TargetText(target))
	if errors.Is(err, host.ErrDriverUnavailable) {
		return resolved, bindingFailure("RECONCILIATION_FAILED", "Host driver "+name+" is not installed.", 1)
	}
	if err != nil {
		return resolved, externalEndpointFailure(err, nil)
	}
	if resolved.PaneID == "" {
		return resolved, bindingPaneMissing(target)
	}
	return resolved, nil
}

// bindExternalTarget rechecks the resolved external pane through the shared
// publication path before binding and subsequent agent naming.
func (b bindingCLI) bindExternalTarget(ctx context.Context, approvals host.ExternalApprovals, name string, resolved host.ResolvedExternalTarget,
	selection bindingSelection,
) (bindingEntry, *host.ExternalAdoption, *output.Failure) {
	endpoint, err := approvals.OpenAdoption(ctx, process.Runner{}, resolved.PaneID)
	if err != nil {
		return bindingEntry{}, nil, guardedDriverFailure(err)
	}
	if endpoint == nil {
		return bindingEntry{}, nil, bindingFailure("RECONCILIATION_FAILED", "Host driver "+name+" is not installed.", 1)
	}
	observed, failure := observeGuardedExternal(ctx, endpoint, resolved.Socket, resolved.PaneID)
	if failure != nil {
		return bindingEntry{}, nil, failure
	}
	unchanged := func(current discoveryCandidate) bool {
		return current.fence.server == observed.fence.server && current.fence.process == observed.fence.process &&
			reflect.DeepEqual(current.fence.marker, observed.fence.marker)
	}
	entry, _, _, failure := b.bindExternal(ctx, guardedExternalTarget{endpoint, observed}, selection, unchanged, resolved.Socket)
	return entry, endpoint, failure
}

// builtInNameDocument is native's Bound name in a built-in member pane:
// name_bound_agent asks every non-tmux host, and the built-in host has no
// agent names, so agentName is not_linked.
func builtInNameDocument(entry bindingEntry) func(bindCompletion) any {
	return func(completion bindCompletion) any {
		var warnings []any
		if warning := completion.jsonWarning(); warning != nil {
			warnings = append(warnings, warning)
		}
		return struct {
			boundIdentityDocument
			AgentName *agentNameDocument   `json:"agentName"`
			Session   bindingCallerSession `json:"session"`
			Warnings  []any                `json:"warnings,omitempty"`
		}{boundIdentityJSON(entry.identity, entry.binding.PaneID), agentNameMember("not_linked", "", ""),
			completion.document(), warnings}
	}
}

func bindingSuccess(entry bindingEntry) bindingReport {
	document := func(completion bindCompletion) any {
		var warnings []any
		if warning := completion.jsonWarning(); warning != nil {
			warnings = append(warnings, warning)
		}
		return struct {
			boundIdentityDocument
			Session  bindingCallerSession `json:"session"`
			Warnings []any                `json:"warnings,omitempty"`
		}{boundIdentityJSON(entry.identity, entry.binding.PaneID), completion.document(), warnings}
	}
	var created *core.Identity
	if entry.identityCreated {
		created = entry.identity
	}
	shellOnly := runtime.CallerAtPrompt(entry.binding.PanePID) || errors.Is(runtime.RefuseShell(context.Background(), entry.binding.PanePID), runtime.ErrShellInFront)
	return bindingReport{
		created: created,
		bound:   entry.binding, completion: &bindCompletion{}, complete: document,
		server:   workspaceBindingServer(entry.binding),
		badge:    &paneBadgeUpdate{binding: entry.binding, identity: *entry.identity, hint: true, explicit: true},
		document: document(bindCompletion{}),
		render: func(w io.Writer) error {
			err := success(w, fmt.Sprintf("Bound %s identity '%s' on pane %s", entry.identity.Lifetime, entry.identity.Name, entry.binding.PaneID))
			if err == nil && shellOnly {
				_, err = fmt.Fprintln(w, "  Only a shell runs there. Until an agent does, messages are not typed but wait in the inbox.")
			}
			return err
		},
	}
}

func (b bindingCLI) callerPaneExists(ctx context.Context, ref ports.PaneRef, caller callerClaim) bool {
	if caller.process.PID == 0 {
		// One read of the exact pane, never the whole inventory.
		listed, err := b.host.PaneListed(ctx, ref)
		return err == nil && listed
	}
	host, ok := b.host.(markedHost)
	if !ok {
		return false
	}
	seen, err := host.Discover(ctx, ref.Server, ref.PaneID)
	if err != nil || seen.Truncated || len(seen.Candidates) != 1 {
		return false
	}
	pane := seen.Candidates[0]
	return pane.Pane == ref && caller.matchesServer(pane.Server) && pane.Process == caller.process
}

// bind is shared by add/name and the run composition. The supplied reference
// is an exact pane on an explicit socket. caller pins the server and any ancestry evidence.
func (b bindingCLI) bind(ctx context.Context, ref ports.PaneRef, caller callerClaim, selected bindingSelection) (entry bindingEntry, failure *output.Failure) {
	// Native bind_with_origin creates or resolves the named identity after
	// the pane preflight and before observe_for_binding, so a failure past
	// the preflight leaves what native's creation left (settleCreation).
	created, original := false, selected
	defer func() {
		if failure != nil && created {
			failure = b.settleCreation(ctx, original, failure)
		}
		entry.ownsCreation = failure == nil && created
	}()
	if selected.rememberedStart != nil && (selected.id != selected.rememberedStart.Identity.ID || selected.id == "" ||
		selected.save || selected.autoNamed || selected.renameAuto || selected.explicitLegacy || selected.orphan != nil ||
		caller.process.PID == 0 || caller.server.ID == "") {
		return bindingEntry{}, bindingUnverified()
	}
	if selected.resume != nil && (selected.id != selected.resume.Identity.ID || selected.save || selected.renameAuto || selected.autoNamed) {
		return bindingEntry{}, bindingUnverified()
	}
	if b.host == nil || b.process == nil || !b.callerPaneExists(ctx, ref, caller) {
		if selected.frozen != nil {
			return bindingEntry{}, bindingUnverified()
		}
		return bindingEntry{}, bindingPaneMissing(ref.PaneID)
	}
	created = true
	serverID := caller.server.ID
	if selected.rememberedStart == nil {
		var err error
		serverID, err = b.host.EnsureServerID(ctx, ref.Server)
		if err != nil {
			return bindingEntry{}, bindingUnverified()
		}
	}
	probe, err := b.host.ProbeBinding(ctx, ref)
	pane := bindingPane(probe, ref)
	if err != nil || pane == nil || probe.Server.ID != serverID || (caller.serverPID != 0 && probe.Server.PID != caller.serverPID) ||
		!caller.matchesEndpoint(probe.Server, pane) {
		return bindingEntry{}, bindingUnverified()
	}
	if selected.frozen != nil && !b.stillFrozen(ctx, *selected.frozen, probe.Server, pane) {
		return bindingEntry{}, bindingUnverified()
	}
	if selected.rememberedStart != nil && (serverID == "" || pane.Marker != nil) {
		return bindingEntry{}, bindingUnverified()
	}
	key := core.EndpointKey{Host: "tmux", ServerID: probe.Server.ID, PaneID: ref.PaneID}
	selected.destination = key
	if entry, found, failure := b.reuseAutomatic(ctx, key, probe, selected); failure != nil || found {
		// Native name_auto_identity is its own path, with no creation.
		created = false
		return entry, failure
	}
	if selected.renameAuto {
		selected.reconcileSavedName = true
		selected.reconcileTemporaryName = true
	}
	var legacy string
	if pane.Marker == nil {
		legacy, err = b.host.LegacyBindingMarker(ctx, ref)
		if err != nil || legacy != "" && !selected.explicitLegacy {
			// Native refuse_automatic_legacy is part of the preflight.
			created = false
			return bindingEntry{}, bindingUnverified()
		}
	}
	if failure := b.refuseHeldPane(ctx, key, probe.Server, *pane, caller.pane == ref, selected.renameAuto); failure != nil {
		return bindingEntry{}, failure
	}
	if snapshot := selected.rememberedStart; snapshot != nil && snapshot.PriorBinding != nil {
		selected.rememberedStart, err = b.reconcilePriorBinding(ctx, selected, snapshot, b.probePriorBinding(ctx, b.root, *snapshot.PriorBinding))
		if err != nil {
			return bindingEntry{}, bindingRejected(err)
		}
		if selected.rememberedStart.PriorBinding != nil {
			return bindingEntry{}, b.nameActive(ctx, selected.rememberedStart.Identity, *selected.rememberedStart.PriorBinding, caller.pane == ref)
		}
	}
	if selected, err = b.reconcileNamedBeforeBind(ctx, selected); err != nil {
		return bindingEntry{}, bindingRejected(err)
	}
	recheckDestination := selected.savedNameEntry != nil
	// A resume --new (freshResume) reconciles the prior binding like a resume:
	// native fresh binds through bind_existing_identity (reconcile_before_bind).
	prior := &selected.resume
	if selected.freshResume != nil {
		prior = &selected.freshResume
	}
	if snapshot := *prior; snapshot != nil && snapshot.PriorBinding != nil {
		*prior, err = b.reconcilePriorBinding(ctx, selected, snapshot, b.probePriorBinding(ctx, b.root, *snapshot.PriorBinding))
		if err != nil {
			return bindingEntry{}, bindingRejected(err)
		}
		recheckDestination = true
	}
	if recheckDestination {
		fresh, err := b.host.ProbeBinding(ctx, ref)
		current := bindingPane(fresh, ref)
		if err != nil || fresh.Server != probe.Server || !reflect.DeepEqual(current, pane) ||
			selected.frozen != nil && !b.stillFrozen(ctx, *selected.frozen, fresh.Server, current) {
			return bindingEntry{}, bindingUnverified()
		}
		if current.Marker == nil {
			value, err := b.host.LegacyBindingMarker(ctx, ref)
			if err != nil || value != legacy {
				return bindingEntry{}, bindingUnverified()
			}
		}
	}
	var existing bindingEntry
	var occupant bindingEntry
	var markerOwned bool
	var publishedReservation *core.BindingReservation
	err = b.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		existing, err = readBindingSelection(tx, selected)
		if err != nil {
			return err
		}
		bindings := tx.Bindings()
		occupant.binding, err = bindings.FindByEndpoint(key)
		if err != nil {
			return err
		}
		if occupant.binding != nil {
			occupant.identity, err = tx.Identities().FindByID(occupant.binding.IdentityID)
			return err
		}
		if pane.Marker != nil {
			markerOwned, err = bindings.BindingExists(pane.Marker.BindingID)
			if err != nil {
				return err
			}
			if markerOwned {
				publishedReservation, err = bindings.FindReservationByEndpoint(key)
			}
		}
		return err
	})
	if err != nil {
		return bindingEntry{}, bindingRejected(err)
	}
	if selected.id != "" && existing.identity == nil {
		return bindingEntry{}, identityMissing(string(selected.id))
	}
	if occupant.binding != nil {
		if occupant.identity == nil {
			return bindingEntry{}, bindingUnverified()
		}
		state, _ := core.EvaluateBinding(*occupant.identity, occupant.binding, probe)
		if state == core.BindingActive {
			if existing.identity != nil && occupant.identity.ID == existing.identity.ID {
				return b.reuseBinding(ctx, occupant, selected, key, false)
			}
			failure := bindingFailure("PANE_ALREADY_BOUND", "Pane is already bound to another name.", 5)
			if selected.renameAuto {
				failure.Suggestion = namedPaneAdvice(occupant.identity.Name, selected.name.DisplayName(), existing.identity != nil)
			}
			return bindingEntry{}, failure
		}
		if state == core.BindingMarkerMismatch && (existing.identity == nil || existing.identity.ID != occupant.identity.ID) {
			return bindingEntry{}, contestedPaneTaken(*occupant.identity, *occupant.binding)
		}
		// An unfamiliar marker or changed pane is not permission to adopt it.
		return bindingEntry{}, bindingUnverified()
	}
	if pane.Marker != nil {
		orphan, failure := b.orphanRecovery(ctx, *pane.Marker, probe.Server, markerOwned, publishedReservation)
		if failure != nil {
			return bindingEntry{}, failure
		}
		selected.orphan = orphan
	}
	selected.markerRead = true
	if existing.binding != nil && !movedBinding(existing.binding, selected.moving) {
		switch state, _ := core.EvaluateBinding(*existing.identity, existing.binding, b.probePriorBinding(ctx, b.root, *existing.binding)); state {
		case core.BindingActive:
			return bindingEntry{}, b.nameActive(ctx, *existing.identity, *existing.binding, caller.pane == ref)
		case core.BindingEndpointLost:
			if existing.identity.Lifetime == core.LifetimeTemporary {
				return bindingEntry{}, bindingUnverified()
			}
		default:
			return bindingEntry{}, bindingUnverified()
		}
	}
	target := core.Binding{
		ID: core.BindingID(talkUUID()), Server: probe.Server, PaneID: pane.ID, PanePID: pane.PID,
		PaneIncarnation: pane.Incarnation,
	}
	identity, reservation, identityCreated, failure := b.reserveBinding(ctx, selected, existing, target)
	if failure != nil {
		return bindingEntry{}, failure
	}
	selected = selected.reserved(identity)
	endpoint := b.tmuxPublication()
	switch {
	case legacy != "":
		endpoint.publish = func(ctx context.Context, target core.Binding, identity core.Identity) (bool, error) {
			return b.host.PublishBindingReplacingLegacy(ctx, target, identity, legacy)
		}
	case selected.orphan != nil:
		endpoint.publish = func(ctx context.Context, target core.Binding, identity core.Identity) (bool, error) {
			return b.host.PublishBindingReplacingOrphan(ctx, target, identity, selected.orphan.marker)
		}
	}
	entry, failure = b.publishReservedBinding(ctx, *identity, reservation, existing.binding, selected, endpoint)
	entry.identityCreated = identityCreated && failure == nil
	return entry, failure
}

// readAutomaticBinding is the first branch of native name_auto_identity.
// A recorded automatic identity must be verified and renamed or refused
// before the requested name can enter the ordinary binding path.
// reuseAutomatic is native core name_auto_identity (operations.rs:1448-1511),
// which native Bind calls only without a pane selector (binding_command.rs
// 584-590), Go's name on the caller's pane: an Active automatic identity on
// it is renamed to the requested name (saved with --save). An explicit
// pane target always binds through bind_identity_with_creation.
func (b bindingCLI) reuseAutomatic(ctx context.Context, key core.EndpointKey, probe core.EndpointProbe, selected bindingSelection,
) (bindingEntry, bool, *output.Failure) {
	if !selected.renameAuto {
		return bindingEntry{}, false, nil
	}
	auto, failure := b.readAutomaticBinding(ctx, key, probe, selected)
	if failure != nil || auto.identity == nil {
		return bindingEntry{}, false, failure
	}
	entry, failure := b.reuseBinding(ctx, auto, selected, key, true)
	return entry, true, failure
}

func (b bindingCLI) readAutomaticBinding(ctx context.Context, key core.EndpointKey, probe core.EndpointProbe,
	selected bindingSelection,
) (bindingEntry, *output.Failure) {
	var automatic bindingEntry
	err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		binding, err := tx.Bindings().FindByEndpoint(key)
		if err != nil || binding == nil {
			return err
		}
		identity, err := tx.Identities().FindByID(binding.IdentityID)
		if err != nil {
			return err
		}
		if identity == nil {
			return bindingUnverified()
		}
		if !identity.AutoNamed {
			return nil
		}
		state, _ := core.EvaluateBinding(*identity, binding, probe)
		if state != core.BindingActive {
			return bindingUnverified()
		}
		requested, err := tx.Identities().FindByCanonicalName(selected.name.CanonicalName())
		if err != nil {
			return err
		}
		if requested != nil && requested.ID != identity.ID {
			return bindingNameTaken(selected.name.DisplayName())
		}
		automatic = bindingEntry{identity: identity, binding: binding}
		return nil
	})
	return automatic, bindingRejected(err)
}

// refuseHeldPane protects a pane that a member of another TMT store holds: its
// marker names a member and a binding this store does not know, and the process
// it names still runs there. A mark that this store's own member left behind is
// an orphan, not somebody else's. The pane may be taken back from inside, by a member this store
// records in it or by a person who names it there. It answers before anything
// is written, so a refusal leaves nothing half done.
func (b bindingCLI) refuseHeldPane(ctx context.Context, key core.EndpointKey, server core.ServerEvidence,
	pane core.PaneObservation, inside, named bool,
) *output.Failure {
	marker := pane.Marker
	if marker == nil || inside && named || marker.PanePID != pane.PID || !validOrphanMarker(*marker, server) {
		return nil
	}
	var known bool
	if err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		if known, err = tx.Bindings().BindingExists(marker.BindingID); err != nil || known {
			return err
		}
		own, err := tx.Identities().FindByID(marker.IdentityID)
		if known = own != nil; err != nil || known || !inside {
			return err
		}
		recorded, err := tx.Bindings().FindByEndpoint(key)
		known = recorded != nil
		return err
	}); err != nil {
		return bindingRejected(err)
	}
	if known {
		return nil
	}
	failure := bindingFailure("PANE_ALREADY_BOUND", fmt.Sprintf(
		"Pane %s carries the mark of '%s', a member that this TMT data directory does not know, and its process still runs. Nothing was changed.", pane.ID, marker.Name), 5)
	failure.Suggestion = "Use another pane. To take this one over, run in it: " + flavor.Binary + " name <name>"
	return failure
}

// bindingContested refuses to bind a member elsewhere while the process of its
// recorded pane still runs: it could be started twice.
func bindingContested(identity core.Identity, binding core.Binding) *output.Failure {
	failure := bindingFailure("NAME_ALREADY_ACTIVE", fmt.Sprintf(
		"%s is recorded in pane %s, whose process still runs, though the pane lost its mark. Nothing was changed.", identity.Name, binding.PaneID), 5)
	failure.Suggestion = contestedNextStep(identity, binding)
	return failure
}

// contestedNextStep names both ways to settle a contested pane. Both run in
// that pane, so neither needs it closed.
func contestedNextStep(identity core.Identity, binding core.Binding) string {
	return fmt.Sprintf("If %s is still in pane %s, run in it: %s. If not, run in it: %s unbind",
		identity.Name, binding.PaneID, newBindingConflict(identity, binding).NextStep, flavor.Binary)
}

// contestedPaneTaken answers a bind of another member in a contested pane.
func contestedPaneTaken(identity core.Identity, binding core.Binding) *output.Failure {
	failure := bindingFailure("PANE_ALREADY_BOUND", fmt.Sprintf(
		"Pane %s is still recorded for %s, though it lost that mark. Nothing was changed.", binding.PaneID, identity.Name), 5)
	failure.Suggestion = contestedNextStep(identity, binding) + ", then this command again."
	return failure
}

// orphanRecovery is native observe_for_binding's orphan_marker
// (tmt-core binding/operations.rs:404-414 and its stale reservation check):
// a well-formed marker on this server whose binding no longer exists may be
// replaced by a conditional publication; one whose binding is still a pending
// reservation only after that exact publisher is gone or its lease expired.
// owned and published are read with the occupant, in the caller's
// transaction; tmux and external plain add share it.
func (b bindingCLI) orphanRecovery(ctx context.Context, marker core.BindingMarker, server core.ServerEvidence,
	owned bool, published *core.BindingReservation,
) (*orphanBindingRecovery, *output.Failure) {
	if !validOrphanMarker(marker, server) {
		return nil, bindingUnverified()
	}
	orphan := &orphanBindingRecovery{marker: marker}
	if owned {
		if published == nil ||
			published.Target.ID != marker.BindingID ||
			published.Target.IdentityID != marker.IdentityID ||
			published.Target.Server != server ||
			published.Target.PanePID != marker.PanePID ||
			!b.stalePublisher(ctx, *published) {
			return nil, bindingUnverified()
		}
		orphan.stale = published
	}
	return orphan, nil
}

func validOrphanMarker(marker core.BindingMarker, server core.ServerEvidence) bool {
	canonical := func(id string) bool {
		return core.ValidUUID(id) && id != "00000000-0000-0000-0000-000000000000"
	}
	return marker.ServerID == server.ID &&
		canonical(string(marker.BindingID)) && canonical(string(marker.IdentityID))
}

func (b bindingCLI) stalePublisher(ctx context.Context, reservation core.BindingReservation) bool {
	if b.now() >= reservation.ExpiresAtMs {
		return true
	}
	owner := reservation.Publisher
	if owner.PID == 0 || owner.PID > math.MaxInt32 {
		return false
	}
	expected := runtime.Incarnation{PID: int(owner.PID), Start: owner.StartIdentity}
	observed, err := b.process(ctx, expected.PID)
	return err == nil && expected.Valid() &&
		(observed.State == runtime.UnreapedZombie || observed.Match(expected) == runtime.Gone)
}

func (recovery orphanBindingRecovery) recheck(bindings ports.BindingRepo, key core.EndpointKey) error {
	if recovery.stale != nil {
		current, err := bindings.FindReservationByEndpoint(key)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(current, recovery.stale) {
			return bindingUnverified()
		}
		cleared, err := bindings.ReleaseReservation(*current)
		if err != nil {
			return err
		}
		if !cleared {
			return bindingUnverified()
		}
	}
	owned, err := bindings.BindingExists(recovery.marker.BindingID)
	if err != nil {
		return err
	}
	if owned {
		return bindingUnverified()
	}
	return nil
}

func (b bindingCLI) reserveBinding(ctx context.Context, selected bindingSelection, existing bindingEntry,
	target core.Binding,
) (*core.Identity, core.BindingReservation, bool, *output.Failure) {
	key := core.EndpointKey{Host: target.Server.Host, ServerID: target.Server.ID, PaneID: target.PaneID}
	publisher, err := b.process(ctx, os.Getpid())
	if err != nil || publisher.State != runtime.Alive || !publisher.Incarnation.Valid() {
		return nil, core.BindingReservation{}, false, bindingUnverified()
	}
	now := b.now()
	expires, ok := core.CheckedDeadline(now, bindingLeaseMs)
	if !ok {
		return nil, core.BindingReservation{}, false, bindingUnverified()
	}
	reservation := core.BindingReservation{
		Target:      target,
		Publisher:   core.ProcessIncarnation{PID: uint64(publisher.Incarnation.PID), StartIdentity: publisher.Incarnation.Start},
		CreatedAtMs: now, ExpiresAtMs: expires,
	}
	if existing.binding != nil {
		reservation.OldBindingID = &existing.binding.ID
	}
	if selected.orphan != nil {
		reservation.ExpectedBindingID = &selected.orphan.marker.BindingID
	}
	// The target pane's reservation and its publisher are observed before
	// the write, as native's observation is (target_reservation,
	// target_stale); the transaction only compares.
	var observedHeld *core.BindingReservation
	if err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		observedHeld, err = tx.Bindings().FindReservationByEndpoint(key)
		return err
	}); err != nil {
		return nil, core.BindingReservation{}, false, bindingRejected(err)
	}
	// The identity's own reservation is observed the same way
	// (identity_reservation, identity_stale); a new identity has none.
	var observedOwn *core.BindingReservation
	if existing.identity != nil {
		if err := b.store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			observedOwn, err = tx.Bindings().FindReservationByIdentity(existing.identity.ID)
			return err
		}); err != nil {
			return nil, core.BindingReservation{}, false, bindingRejected(err)
		}
	}
	liveHeld := observedHeld != nil && !b.stalePublisher(ctx, *observedHeld)
	liveOwn := observedOwn != nil && !b.stalePublisher(ctx, *observedOwn)
	// Recovering a dead publisher's reservation needs a caller that read
	// the pane's marker with the target (selected.markerRead): then a nil
	// orphan is native's 'no marker' arm.
	recovers := selected.markerRead
	var identity *core.Identity
	var created bool
	err = b.store.Write(ctx, func(tx ports.StoreTx) error {
		// The lease begins with the write, which may have waited for the store.
		now = b.now()
		if expires, ok = core.CheckedDeadline(now, bindingLeaseMs); !ok {
			return bindingUnverified()
		}
		reservation.CreatedAtMs, reservation.ExpiresAtMs = now, expires
		// Native reserve (binding/operations.rs:519-543), before any
		// release: the target pane's reservation must be the observed one
		// (one present now is PaneAlreadyBound, an observed one that
		// disappeared is Unverified), and one whose publisher is alive is
		// PaneAlreadyBound. A stale one is finished below.
		held, err := tx.Bindings().FindReservationByEndpoint(key)
		if err != nil {
			return err
		}
		switch {
		case held != nil && (liveHeld || !reflect.DeepEqual(held, observedHeld)):
			return bindingFailure("PANE_ALREADY_BOUND", "Pane is already bound to another name.", 5)
		case held == nil && observedHeld != nil:
			return bindingUnverified()
		}
		if selected.orphan != nil {
			if err := selected.orphan.recheck(tx.Bindings(), key); err != nil {
				return err
			}
		}
		if err := verifyBindingLaunchSelection(tx, selected); err != nil {
			return err
		}
		current, err := readBindingSelection(tx, selected)
		if err != nil {
			return err
		}
		if selected.guardedName && current.identity != nil {
			return bindingNameTaken(selected.name.DisplayName())
		}
		if !sameBindingEntryForCLI(existing, current) && !sameMovedEntry(existing, current, selected.moving) ||
			(selected.autoNamed && current.identity != nil) {
			return bindingUnverified()
		}
		identity = current.identity
		created = identity == nil
		if identity == nil {
			identity, err = insertBindingIdentity(tx, selected, now)
			if err != nil {
				return err
			}
		} else if selected.save && identity.Lifetime == core.LifetimeTemporary {
			identity, err = promoteBindingIdentity(tx, identity.ID, now)
			if err != nil {
				return err
			}
		}
		reservation.Target.IdentityID = identity.ID
		if recovers {
			// Native reserve (:540-569): a stale reservation of the pane is
			// finished when the pane has no marker (the marker case is
			// orphan.recheck's above), and a stale reservation of this
			// identity for another pane is finished too; a live one, one
			// that changed since the observation, and a failed finish are
			// Unverified.
			finish := func(stale *core.BindingReservation) error {
				released, err := tx.Bindings().ReleaseReservation(*stale)
				if err == nil && !released {
					err = bindingUnverified()
				}
				return err
			}
			if held != nil && selected.orphan == nil {
				if err := finish(held); err != nil {
					return err
				}
			}
			// The pane's reservation may be this identity's own; it was
			// handled as the pane's.
			ownIsPane := observedOwn != nil && observedHeld != nil && observedOwn.Target.ID == observedHeld.Target.ID
			if existing.identity != nil && !ownIsPane {
				own, err := tx.Bindings().FindReservationByIdentity(identity.ID)
				if err != nil {
					return err
				}
				if !reflect.DeepEqual(own, observedOwn) || own != nil && liveOwn {
					return bindingUnverified()
				}
				if own != nil {
					if err := finish(own); err != nil {
						return err
					}
				}
			}
		}
		for _, read := range []func() (*core.BindingReservation, error){
			func() (*core.BindingReservation, error) { return tx.Bindings().FindReservationByIdentity(identity.ID) },
			func() (*core.BindingReservation, error) { return tx.Bindings().FindReservationByEndpoint(key) },
		} {
			stored, err := read()
			if err != nil {
				return err
			}
			if stored != nil && now >= stored.ExpiresAtMs {
				if _, err := tx.Bindings().ReleaseReservation(*stored); err != nil {
					return err
				}
			}
		}
		reserved, err := tx.Bindings().Reserve(reservation, current.binding)
		if err != nil {
			return err
		}
		if !reserved {
			return bindingUnverified()
		}
		return nil
	})
	if err != nil {
		return nil, core.BindingReservation{}, false, bindingRejected(err)
	}
	return identity, reservation, created || selected.createdSaved, nil
}

// reconcilePriorBinding mirrors native reconcile_before_bind. Only
// the exact pre-probe selection can be touched or detached. Reconciliation
// commits independently of the later reservation and marker publication.
func (b bindingCLI) reconcilePriorBinding(ctx context.Context, selection bindingSelection, candidate *core.ResumeSnapshot, probe core.EndpointProbe) (*core.ResumeSnapshot, error) {
	prior := bindingEntry{identity: &candidate.Identity, binding: candidate.PriorBinding}
	current, err := b.reconcilePriorEntry(ctx, selection, prior, probe)
	if err != nil {
		return nil, err
	}
	successor := *candidate
	successor.PriorBinding = current.binding
	return &successor, nil
}

// reserved follows a reservation that created the replacement of a retired
// temporary name: activation must compare the new unbound identity, not the
// vacancy left by retirement.
func (s bindingSelection) reserved(identity *core.Identity) bindingSelection {
	if s.reconcileTemporaryName && s.savedNameEntry != nil && s.savedNameEntry.identity == nil {
		s.savedNameEntry = &bindingEntry{identity: identity}
	}
	return s
}

// reconcileNamedBeforeBind is native bind_with_origin's named_entry and
// reconcile_before_bind (tmt-core binding/operations.rs:34-55, 214-218) for
// an explicit name: the named identity's recorded binding is probed and
// reconciled (a lost temporary retired, a lost saved one detached) before
// the bind; Unknown evidence refuses. tmux and external plain add share it.
func (b bindingCLI) reconcileNamedBeforeBind(ctx context.Context, selected bindingSelection) (bindingSelection, error) {
	if !selected.reconcileSavedName {
		return selected, nil
	}
	var prior bindingEntry
	err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		prior, err = readBindingSelection(tx, selected)
		return err
	})
	if err != nil {
		return selected, err
	}
	if selected.reconcileTemporaryName && prior.identity != nil && prior.identity.Lifetime == core.LifetimeTemporary {
		return b.reconcileTemporaryNameBinding(ctx, selected, prior)
	}
	return b.reconcileSavedNameBinding(ctx, b.root, selected, prior)
}

func (b bindingCLI) reconcileSavedNameBinding(ctx context.Context, root home.Root, selection bindingSelection, prior bindingEntry) (bindingSelection, error) {
	if prior.identity == nil || prior.identity.Lifetime != core.LifetimeSaved {
		return selection, nil
	}
	selection.savedNameEntry = &prior
	if prior.binding == nil {
		return selection, nil
	}
	current, err := b.reconcilePriorEntry(ctx, selection, prior, b.probePriorBinding(ctx, root, *prior.binding))
	if err != nil {
		return bindingSelection{}, err
	}
	selection.savedNameEntry = &current
	return selection, nil
}

func (b bindingCLI) reconcilePriorEntry(ctx context.Context, selection bindingSelection, prior bindingEntry, probe core.EndpointProbe) (bindingEntry, error) {
	state, _ := core.EvaluateBinding(*prior.identity, prior.binding, probe)
	if state == core.BindingUnknown ||
		state != core.BindingActive && prior.identity.Lifetime != core.LifetimeSaved && !selection.reconcileTemporaryName {
		return bindingEntry{}, bindingUnverified()
	}
	var successor bindingEntry
	err := b.store.Write(ctx, func(tx ports.StoreTx) error {
		if err := verifyBindingLaunchSelection(tx, selection); err != nil {
			return err
		}
		if state == core.BindingMarkerMismatch {
			if prior.binding.EndpointKey() != selection.destination {
				return bindingContested(*prior.identity, *prior.binding)
			}
			// The same pane is bound again, so the unproved binding gives way.
			detached, err := tx.Bindings().Detach(*prior.binding, b.now())
			if err != nil {
				return err
			}
			if !detached {
				return bindingUnverified()
			}
			successor = bindingEntry{identity: prior.identity}
			return nil
		}
		result, err := reconcileBindingEntry(tx, prior, state, b.now())
		if err != nil {
			return err
		}
		retired := state == core.BindingEndpointLost && prior.identity.Lifetime == core.LifetimeTemporary && result.entry.identity == nil
		if result.state != state && !retired {
			return bindingUnverified()
		}
		successor = result.entry
		return nil
	})
	return successor, err
}

// Native bind_with_origin commits reconciliation, then saves the surviving
// or replacement identity before checking whether the destination accepts it.
func (b bindingCLI) reconcileTemporaryNameBinding(ctx context.Context, selection bindingSelection, prior bindingEntry) (bindingSelection, error) {
	selection.savedNameEntry = &prior
	current := prior
	if prior.binding != nil {
		var err error
		current, err = b.reconcilePriorEntry(ctx, selection, prior, b.probePriorBinding(ctx, b.root, *prior.binding))
		if err != nil {
			return bindingSelection{}, err
		}
	}
	selection.savedNameEntry = &current
	if selection.save {
		var saved *core.Identity
		err := b.store.Write(ctx, func(tx ports.StoreTx) error {
			if err := verifyBindingLaunchSelection(tx, selection); err != nil {
				return err
			}
			var err error
			now := b.now()
			selection.createdSaved = current.identity == nil
			if current.identity == nil {
				saved, err = insertBindingIdentity(tx, selection, now)
			} else {
				saved, err = promoteBindingIdentity(tx, current.identity.ID, now)
			}
			return err
		})
		if err != nil {
			return bindingSelection{}, err
		}
		current.identity = saved
	}
	return selection, nil
}

func (b bindingCLI) probePriorBinding(ctx context.Context, root home.Root, old core.Binding) core.EndpointProbe {
	probe, _ := b.probePriorBindingReason(ctx, root, old)
	return probe
}

// probePriorBindingReason also returns why the pane's host refused to answer.
func (b bindingCLI) probePriorBindingReason(ctx context.Context, root home.Root, old core.Binding) (core.EndpointProbe, error) {
	if old.Server.Host == "tmux" {
		return b.recordedProbe(ctx, old), nil
	}
	if old.Server.PID == 0 || old.Server.PID > 1<<31-1 {
		return core.EndpointProbe{}, nil
	}
	recorded := runtime.Incarnation{PID: int(old.Server.PID), Start: old.Server.StartTime}
	observed, err := b.process(ctx, recorded.PID)
	if err != nil {
		return core.EndpointProbe{}, nil
	}
	switch observed.Match(recorded) {
	case runtime.Gone:
		return core.EndpointProbe{State: core.EndpointProbeDead}, nil
	case runtime.Alive:
		if old.Server.Host != "pty" {
			probe, err := host.ProbeExternalBindingForRebind(ctx, root, process.Runner{}, old)
			if err != nil {
				return core.EndpointProbe{}, err
			}
			return probe, nil
		}
		pane, err := pty.ObservePane(ctx, root, old.PaneID)
		if err != nil || pane.Socket != old.Server.Socket || pane.Supervisor.PID != old.Server.PID ||
			pane.Supervisor.StartIdentity != old.Server.StartTime {
			return core.EndpointProbe{}, nil
		}
		current := core.PaneObservation{ID: pane.PaneID, PID: pane.ReportedPanePID, Marker: pane.Marker}
		if pane.Running {
			current.Incarnation = &pane.Pane.StartIdentity
		}
		return core.EndpointProbe{State: core.EndpointProbeLive, Server: old.Server, Panes: []core.PaneObservation{current}}, nil
	default:
		return core.EndpointProbe{}, nil
	}
}

func verifyBindingLaunchSelection(tx ports.StoreTx, selected bindingSelection) error {
	if selected.savedNameEntry != nil {
		current, err := readBindingSelection(tx, selected)
		if err != nil {
			return err
		}
		if !sameBindingEntryForCLI(*selected.savedNameEntry, current) {
			return bindingUnverified()
		}
	}
	if selected.rememberedStart != nil {
		expected := selected.rememberedStart
		if selected.id != expected.Identity.ID || expected.Selected == nil {
			return bindingUnverified()
		}
		current, err := tx.Bindings().ReadRememberedStart(expected.Selected.Driver, expected.Selected.ProviderSession)
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(current, expected) {
			return bindingUnverified()
		}
		return nil
	}
	if selected.freshResume == nil {
		return verifyBindingResume(tx, selected.resume)
	}
	current, err := tx.Bindings().ReadResume(selected.freshResume.Identity.ID)
	if err != nil {
		return err
	}
	if current == nil || !selected.freshResume.SameConversation(*current) ||
		!reflect.DeepEqual(current.PriorBinding, selected.freshResume.PriorBinding) {
		return resumeConflict()
	}
	return nil
}

func verifyBindingResume(tx ports.StoreTx, expected *core.ResumeSnapshot) error {
	if expected == nil {
		return nil
	}
	err := tx.Bindings().VerifyResume(*expected)
	var failure *core.RequestFailure
	if errors.As(err, &failure) {
		return &output.Failure{Code: failure.Code, Message: failure.Message, Status: failure.Status,
			Reason: failure.Reason, Stage: failure.Stage, Suggestion: failure.Suggestion}
	}
	return err
}

func readBindingSelection(tx ports.StoreTx, selected bindingSelection) (bindingEntry, error) {
	var identity *core.Identity
	var err error
	if selected.id != "" {
		identity, err = tx.Identities().FindByID(selected.id)
	} else {
		identity, err = tx.Identities().FindByCanonicalName(selected.name.CanonicalName())
	}
	if err != nil || identity == nil {
		return bindingEntry{identity: identity}, err
	}
	binding, err := tx.Bindings().FindByIdentity(identity.ID)
	return bindingEntry{identity: identity, binding: binding}, err
}

func sameBindingEntryForCLI(a, b bindingEntry) bool {
	return reflect.DeepEqual(a.identity, b.identity) && reflect.DeepEqual(a.binding, b.binding)
}

type bindingPublication struct {
	publish func(context.Context, core.Binding, core.Identity) (bool, error)
	probe   func(context.Context, core.Binding) (core.EndpointProbe, error)
	clear   func(context.Context, core.Binding, core.Identity) (bool, error)
}

func (b bindingCLI) tmuxPublication() bindingPublication {
	return bindingPublication{b.host.PublishBinding, func(ctx context.Context, binding core.Binding) (core.EndpointProbe, error) {
		return b.host.ProbeBinding(ctx, ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID})
	}, b.clearMarker}
}

func (b bindingCLI) publishReservedBinding(ctx context.Context, identity core.Identity, reservation core.BindingReservation, old *core.Binding, selected bindingSelection, endpoint bindingPublication) (bindingEntry, *output.Failure) {
	target := reservation.Target
	published, err := endpoint.publish(ctx, target, identity)
	if err != nil || !published {
		// A driver that may still run can publish after a cleanup probe.
		if !errors.Is(err, process.ErrChildCleanupUnconfirmed) {
			b.compensatePublication(ctx, reservation, identity, err != nil, endpoint)
		}
		return bindingEntry{}, bindingUnverified()
	}
	probe, err := endpoint.probe(ctx, target)
	state, pane := core.EvaluateBinding(identity, &target, probe)
	if err != nil || pane == nil || pane.Incarnation == nil || state != core.BindingActive {
		if !errors.Is(err, process.ErrChildCleanupUnconfirmed) {
			b.compensatePublication(ctx, reservation, identity, true, endpoint)
		}
		return bindingEntry{}, bindingUnverified()
	}
	result, failure := b.activatePublishedBinding(ctx, identity, reservation, old, selected)
	if failure != nil {
		b.compensatePublication(ctx, reservation, identity, true, endpoint)
	}
	return result, failure
}

// movedBinding reports the old binding a move replaces: its recorded agent
// is exactly the incarnation the verified stop ended, or it still has none.
func movedBinding(binding *core.Binding, stopped *replacedAgent) bool {
	return stopped != nil && binding != nil && binding.ID == stopped.binding && reflect.DeepEqual(binding.Session.Runtime, stopped.agent)
}

// replacedAgent is the ended agent whose binding a start takes over.
type replacedAgent struct {
	binding core.BindingID
	// agent is nil when none was recorded and the pane holds only a shell.
	agent *core.ProcessIncarnation
	// starting is the launcher that the check found in that binding, or nil: one
	// that is gone, or the ended agent's own. Any other one came first.
	starting *core.ProcessIncarnation
}

// stillReplaceable compares the member's binding with the rows that were
// checked, in the write that takes the binding over. A start in the member's own
// pane keeps that binding and shows only its launch until its agent is recorded.
// A launch that commits first is found here, and one that comes later no longer
// finds its binding: of two starts exactly one wins.
func (b bindingCLI) stillReplaceable(tx ports.StoreTx, current *core.Binding, moving *replacedAgent) error {
	if moving == nil || current == nil {
		return nil
	}
	starting, err := tx.Bindings().FindStartingLaunch(current.ID, b.now())
	if err != nil {
		return err
	}
	if !movedBinding(current, moving) || starting != nil && (moving.starting == nil || *starting != *moving.starting) {
		return resumeConflict()
	}
	return nil
}

// sameMovedEntry is native move_entry_matches: the moved entry unchanged, or
// its old launcher has since recorded that agent's exit.
func sameMovedEntry(expected, current bindingEntry, stopped *replacedAgent) bool {
	if !movedBinding(expected.binding, stopped) || current.binding == nil || !reflect.DeepEqual(expected.identity, current.identity) {
		return false
	}
	settled := expected.binding.AfterLaunchExit()
	return reflect.DeepEqual(current.binding, &settled)
}

func (b bindingCLI) activatePublishedBinding(ctx context.Context, identity core.Identity, reservation core.BindingReservation,
	old *core.Binding, selected bindingSelection,
) (bindingEntry, *output.Failure) {
	var result bindingEntry
	err := b.store.Write(ctx, func(tx ports.StoreTx) error {
		if err := verifyBindingLaunchSelection(tx, selected); err != nil {
			return err
		}
		fresh, err := tx.Identities().FindByID(identity.ID)
		if err != nil {
			return err
		}
		if fresh == nil {
			return bindingUnverified()
		}
		if selected.moving != nil {
			current, err := tx.Bindings().FindByIdentity(identity.ID)
			if err != nil {
				return err
			}
			if err := b.stillReplaceable(tx, current, selected.moving); err != nil {
				return err
			}
		}
		binding, err := tx.Bindings().Activate(reservation, old, b.now())
		if err != nil {
			return err
		}
		if binding == nil {
			return bindingUnverified()
		}
		result = bindingEntry{identity: fresh, binding: binding}
		return nil
	})
	if err != nil {
		return bindingEntry{}, bindingRejected(err)
	}
	if selected.moving != nil && old != nil {
		if old.Server.Host == "pty" && b.closeLeftTerminal(ctx, identity, *old) {
			return result, nil
		}
		// The pane that the member left still names it. Its own host clears
		// that marker, best effort, so the pane can take a member again.
		_, _ = b.clearHostMarker(ctx, *old, identity)
	}
	return result, nil
}

// closeLeftTerminal ends the built-in terminal that a member moved out of, with
// the agent it ran: no command could reach it any more. One that stays open is
// named. The command that ends it is named only for the proven supervisor.
func (b bindingCLI) closeLeftTerminal(ctx context.Context, identity core.Identity, old core.Binding) bool {
	text := fmt.Sprintf("%s has moved here, but its old built-in terminal %s did not close.", identity.Name, old.PaneID)
	switch pty.CloseLeftMember(ctx, b.root, identity, old) {
	case pty.LeftClosed:
		return true
	case pty.LeftTaken:
		return false
	case pty.LeftShell:
		text = fmt.Sprintf("%s has moved here. The shell in its old built-in terminal %s keeps running; close it with exit in that shell.", identity.Name, old.PaneID)
	case pty.LeftOpen:
		text += fmt.Sprintf(" End it with: kill %d", old.Server.PID)
	}
	if b.stderr != nil {
		_ = warn(b.stderr, text)
	}
	return false
}

func (b bindingCLI) compensateBinding(ctx context.Context, reservation core.BindingReservation, identity core.Identity, maybePublished bool) {
	b.compensatePublication(ctx, reservation, identity, maybePublished, b.tmuxPublication())
}

func (b bindingCLI) compensatePublication(ctx context.Context, reservation core.BindingReservation, identity core.Identity, maybePublished bool, endpoint bindingPublication) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancel()
	if maybePublished {
		target := reservation.Target
		probe, err := endpoint.probe(cleanup, target)
		if err != nil || probe.State != core.EndpointProbeLive || probe.Server != target.Server {
			return
		}
		found := false
		for _, pane := range probe.Panes {
			if pane.ID != target.PaneID || pane.Incarnation == nil {
				continue
			}
			found = true
			if pane.Marker != nil && pane.Marker.BindingID == target.ID {
				cleared, err := endpoint.clear(cleanup, target, identity)
				if err != nil || !cleared {
					return
				}
			}
			break
		}
		if !found {
			return
		}
	}
	// A stale reservation cannot be released if a later owner replaced it.
	_ = b.store.Write(cleanup, func(tx ports.StoreTx) error {
		_, err := tx.Bindings().ReleaseReservation(reservation)
		return err
	})
}

// settleCreation gives a failed ordinary bind (add, name, run) native's
// durable outcome. Native bind_with_origin commits the named identity's
// creation (identity::create_or_resolve) before observe_for_binding; Go
// checks first and creates with the reservation. When the name had no
// identity, the failure is therefore preceded by that creation here: kept
// for an uncertain outcome (a later retry binds it), and retired at once
// for a deterministic refusal when temporary, in abandon_creation's own
// transaction (native operations.rs:1025-1060). A failed creation is the
// command's error instead, as native creates before binding. An identity chosen by id, a
// resume, a remembered start and guarded add create nothing, as in native.
// The refusal is what the user acts on: native CleanupFailed renders as
// binding_failure(error).with_secondary_error(cleanup) (binding_error.rs),
// and tmt-command-output keeps secondary errors out of the human and JSON
// output, so a failed settle returns the refusal unchanged.
func (b bindingCLI) settleCreation(ctx context.Context, selected bindingSelection, failure *output.Failure) *output.Failure {
	if selected.id != "" || selected.guardedName || selected.resume != nil || selected.freshResume != nil ||
		selected.rememberedStart != nil || selected.name.CanonicalName() == "" {
		return failure
	}
	refused := failure.Code == "PANE_ALREADY_BOUND" || failure.Code == "NAME_ALREADY_ACTIVE" ||
		failure.Code == "PANE_NOT_FOUND" || failure.Code == "PANE_CHANGED"
	// Native commits the creation in its own transaction first; its
	// failure is the command's error (BindingError::Repository).
	var created *core.Identity
	if err := b.store.Write(ctx, func(tx ports.StoreTx) error {
		current, err := readBindingSelection(tx, selected)
		if err != nil || current.identity != nil {
			return err
		}
		created, err = insertBindingIdentity(tx, selected, b.now())
		return err
	}); err != nil {
		return bindingRejected(err)
	}
	if created == nil || !refused || created.Lifetime != core.LifetimeTemporary {
		return failure
	}
	// abandon_creation's own transaction; a failed retire is only native's
	// secondary error.
	_ = b.store.Write(ctx, func(tx ports.StoreTx) error {
		_, err := tx.Identities().Retire(*created, nil, true, b.now())
		return err
	})
	return failure
}

func insertBindingIdentity(tx ports.StoreTx, selected bindingSelection, now uint64) (*core.Identity, error) {
	id := core.IdentityID(talkUUID())
	lifetime := core.LifetimeTemporary
	if selected.save {
		lifetime = core.LifetimeSaved
	}
	if err := tx.Identities().Insert(core.Identity{
		ID: id, Name: selected.name.DisplayName(), CanonicalName: selected.name.CanonicalName(),
		Lifetime: lifetime, AutoNamed: selected.autoNamed,
	}, now); err != nil {
		return nil, err
	}
	identity, err := tx.Identities().FindByID(id)
	if err != nil || identity == nil {
		return nil, bindingUnverified()
	}
	return identity, nil
}

func promoteBindingIdentity(tx ports.StoreTx, id core.IdentityID, now uint64) (*core.Identity, error) {
	if err := tx.Identities().Promote(id, now); err != nil {
		return nil, err
	}
	identity, err := tx.Identities().FindByID(id)
	if err == nil && identity == nil {
		return nil, bindingUnverified()
	}
	return identity, err
}

func (b bindingCLI) reuseBinding(ctx context.Context, observed bindingEntry, selected bindingSelection, key core.EndpointKey, rename bool) (bindingEntry, *output.Failure) {
	identity := observed.identity
	now := b.now()
	err := b.store.Write(ctx, func(tx ports.StoreTx) error {
		if err := verifyBindingLaunchSelection(tx, selected); err != nil {
			return err
		}
		current, err := tx.Identities().FindByID(identity.ID)
		if err != nil {
			return err
		}
		if current == nil || *current != *identity {
			return bindingUnverified()
		}
		reservation, err := tx.Bindings().FindReservationByEndpoint(key)
		if err != nil {
			return err
		}
		if reservation != nil {
			return bindingUnverified()
		}
		ok, err := tx.Bindings().Touch(*observed.binding, now)
		if err != nil {
			return err
		}
		if !ok {
			return bindingUnverified()
		}
		if rename {
			identity, err = b.renameIdentity(ctx, tx, *identity, selected.name, now)
			if err != nil {
				return err
			}
		}
		if selected.save && identity.Lifetime == core.LifetimeTemporary {
			identity, err = promoteBindingIdentity(tx, identity.ID, now)
		}
		return err
	})
	if err != nil {
		return bindingEntry{}, bindingRejected(err)
	}
	if rename {
		_, _ = b.host.PublishBinding(ctx, *observed.binding, *identity)
	}
	return bindingEntry{identity: identity, binding: observed.binding}, nil
}

// namedPaneAdvice is the command for a person or an agent that names its own
// pane, which is owner's: a rename, or owner's name when another member has
// the wanted one.
func namedPaneAdvice(owner, wanted core.Name, taken bool) string {
	if taken {
		return "Use its own name here: " + flavor.Binary + " this -- " + core.CommandWord(string(owner))
	}
	return "Rename it with: " + flavor.Binary + " mv -- " + core.CommandWord(string(owner)) + " " + core.CommandWord(string(wanted))
}

func bindingNameTaken(name core.Name) *output.Failure {
	return bindingFailure("NAME_ALREADY_ACTIVE", fmt.Sprintf("Another identity is already named '%s'.", name), 5)
}

// renameIdentity also decides whose name it is: user.name follows a rename of
// the user's own identity.
func (b bindingCLI) renameIdentity(ctx context.Context, tx ports.StoreTx, current core.Identity, name core.ValidatedName, now uint64) (*core.Identity, error) {
	if name.DisplayName() != current.Name {
		metadata, err := tx.Identities().ReadMetadata(current.ID)
		if err != nil {
			return nil, err
		}
		if metadata[core.UserMark] == "true" && (b.isPerson == nil || !b.isPerson(ctx)) {
			return nil, userOnly(core.UserNameRefused, "mv "+string(current.Name)+" NAME")
		}
	}
	renamed, err := storage.RenameIdentity(tx.Identities(), current, name, now)
	if errors.Is(err, storage.ErrIdentityNameTaken) {
		return nil, bindingNameTaken(name.DisplayName())
	}
	if err == nil && renamed == nil {
		return nil, bindingUnverified()
	}
	return renamed, err
}

func (b bindingCLI) rename(ctx context.Context, selector, change string, enabled bool) output.Report {
	name, err := b.targets.ValidateName(change)
	if err != nil {
		return bindingRejected(err)
	}
	var entry bindingEntry
	var renamed *core.Identity
	err = b.store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		entry, err = readBindingEntry(tx, selector, b.targets)
		if err != nil {
			return err
		}
		if entry.identity == nil {
			return identityMissing(selector)
		}
		renamed, err = b.renameIdentity(ctx, tx, *entry.identity, name, b.now())
		return err
	})
	if err != nil {
		return bindingRejected(err)
	}
	changed := renamed.Name != entry.identity.Name
	type refresh struct {
		ID      string `json:"id"`
		Updated bool   `json:"updated"`
	}
	var pane *refresh
	var server *core.ServerEvidence
	var badge *paneBadgeUpdate
	if changed && entry.binding != nil && entry.binding.Server.Host != "tmux" && entry.binding.Server.Host != "pty" {
		// Native Renamed cosmetics on an external host (host.rs
		// update_binding_cosmetics -> refresh_marker_name): the pane is
		// reported unless the refresh found no marker of this binding.
		server = workspaceBindingServer(entry.binding)
		refreshed, err := host.RefreshExternalMarkerName(ctx, b.root, process.Runner{}, *entry.binding, *renamed)
		if err != nil {
			return bindingFailure("CLEANUP_ERROR", "Could not clean up cosmetic operation resources. Effects may already have occurred.", 1)
		}
		if refreshed != host.MarkerAbsent {
			pane = &refresh{ID: entry.binding.PaneID, Updated: refreshed == host.MarkerUpdated}
		}
		// Native name_bound_agent after a changed Renamed on an external host
		// (binding_command.rs:456-500), as after an external bind.
		endpoint, err := host.ReadExternalApprovals(b.root).OpenAdoption(ctx, process.Runner{}, entry.binding.PaneID)
		if errors.Is(err, process.ErrChildCleanupUnconfirmed) {
			return bindingFailure("CLEANUP_ERROR", "Could not clean up cosmetic operation resources. Effects may already have occurred.", 1)
		}
		if err == nil && endpoint != nil {
			names, failure := guardedNameExternalAgent(ctx, endpoint, *entry.binding, *renamed)
			if failure != nil {
				return failure
			}
			return guardedAddSuccess{bindingReport{server: server, document: struct {
				Renamed      bool                `json:"renamed"`
				PreviousName core.Name           `json:"previousName"`
				Identity     identityDocument    `json:"identity"`
				Pane         *refresh            `json:"pane"`
				AgentName    *agentNameDocument  `json:"agentName,omitempty"`
				Warnings     []map[string]string `json:"warnings,omitempty"`
			}{changed, entry.identity.Name, identityJSON(renamed), pane, names.agentName, names.warnings},
				render: func(w io.Writer) error {
					return success(w, fmt.Sprintf("Renamed %s to %s", entry.identity.Name, renamed.Name))
				}}, names.diagnostic, names.hint}
		}
	} else if changed && entry.binding != nil {
		server = workspaceBindingServer(entry.binding)
		probe := b.recordedProbe(ctx, *entry.binding)
		if state, _ := core.EvaluateBinding(*entry.identity, entry.binding, probe); state == core.BindingActive {
			ok, _ := b.host.PublishBinding(ctx, *entry.binding, *renamed)
			pane = &refresh{ID: entry.binding.PaneID, Updated: ok}
			if ok {
				badge = &paneBadgeUpdate{binding: entry.binding, identity: *renamed, explicit: true, enabled: &enabled}
			}
		}
	}
	return bindingReport{server: server, badge: badge, document: struct {
		Renamed      bool             `json:"renamed"`
		PreviousName core.Name        `json:"previousName"`
		Identity     identityDocument `json:"identity"`
		Pane         *refresh         `json:"pane"`
	}{changed, entry.identity.Name, identityJSON(renamed), pane}, render: func(w io.Writer) error {
		if changed {
			return success(w, fmt.Sprintf("Renamed %s to %s", entry.identity.Name, renamed.Name))
		}
		_, err := fmt.Fprintf(w, "%s already has this name\n", clistyle.Escape(string(renamed.Name)))
		return err
	}}
}

func (b bindingCLI) remove(ctx context.Context, selector string, force bool) output.Report {
	entry, err := b.findEntry(ctx, selector)
	if err != nil {
		return bindingRejected(err)
	}
	if entry.identity == nil {
		return identityMissing(selector)
	}
	identity, binding := *entry.identity, entry.binding
	var agent *api.IdentityAgent // It, or programs, may still run: a person said so.
	var shell shellLeft
	// A saved member needs a yes: --force, or the person's to a question that
	// says it is deleted. Nobody to ask means that --force comes first.
	confirmed, said := force || identity.Lifetime != core.LifetimeSaved, notAsked
	if ask := b.ask; ask != nil {
		b.ask = func(question string) personAnswer { said = ask(question); return said }
	}
	refuse := func(failure *output.Failure) output.Report {
		if !confirmed && said == notAsked {
			return removalNeedsForce()
		}
		return failure
	}
	// A temporary member that lost its pane with the stop may be retired already.
	// What is left of it goes as in every remove.
	retired, stopped := false, false
	if binding != nil && b.ask != nil && b.stop != nil && b.agentRuns(ctx, *binding) {
		var after bindingEntry
		var refusal *output.Failure
		if after, stopped, agent, refusal = b.askToStop(ctx, bindingEntry{identity: &identity, binding: binding}); refusal != nil {
			return refuse(refusal)
		}
		binding, retired = after.binding, after.identity == nil
		confirmed = confirmed || stopped
	}
	var active bool
	if binding != nil && agent == nil {
		b.settleEnded(ctx, b.root, *binding)
		// Native remove observes a binding on its own host (Host::for_server).
		probe := b.probePriorBinding(ctx, b.root, *binding)
		state, _ := core.EvaluateBinding(identity, binding, probe)
		active = state == core.BindingActive
		if failure := b.checkRemovable(ctx, identity, *binding, state); failure != nil {
			if agent, failure = b.askAnyway(ctx, identity, *binding, failure); failure != nil {
				return refuse(failure)
			}
		} else if agent, shell, failure = b.askShellPrograms(ctx, identity, *binding, active); failure != nil {
			return refuse(failure)
		}
	}
	if !confirmed && agent == nil {
		if failure := b.askToRemove(identity); failure != nil {
			return failure
		}
	}
	var left []string
	if agent == nil {
		if !retired {
			if err := b.retireIdentity(ctx, identity, binding, active); err != nil {
				now, readErr := b.findEntry(ctx, string(identity.ID))
				if !stopped || readErr != nil || now.identity != nil {
					return bindingRejected(err)
				}
			}
		}
		left = pty.CloseOwnedAuxiliaries(ctx, b.root, identity.ID)
	} else {
		left = b.extraTerminals(ctx, identity.ID, false)
	}
	pane, paneReason := "", ""
	if shell.unproven {
		pane, paneReason = "kept", terminalStaysOpen(identity.Name)
	}
	if agent == nil && binding != nil && binding.Server.Host == "pty" && !shell.unproven {
		// Native close_kept_terminal: host::close_removed_member closes the
		// removed member's kept terminal, advisory.
		_ = pty.CloseRemovedMember(ctx, b.root, *binding)
	}
	still := takeOut(ctx, b.root, identity.ID, identity.Name)
	return bindingReport{
		server: workspaceBindingServer(binding), badge: &paneBadgeUpdate{binding: binding, identity: identity, ended: true},
		document: struct {
			Removed       bool             `json:"removed"`
			Identity      identityDocument `json:"identity"`
			TerminalsLeft []string         `json:"terminalsLeft,omitempty"`
			Pane          string           `json:"pane,omitempty"`
			PaneReason    string           `json:"paneReason,omitempty"`
			StillListed   []string         `json:"stillListed,omitempty"`
		}{true, identityJSON(&identity), left, pane, paneReason, still}, render: func(w io.Writer) error {
			if agent != nil {
				return errors.Join(success(w, fmt.Sprintf("%s was removed. %s; TMT no longer controls it.", identity.Name, stillRuns(agent, shell.programs))),
					warnTerminalsGoOn(w, left), warnStillListed(w, identity.Name, still))
			}
			if err := success(w, fmt.Sprintf("Removed identity '%s'; exchanges are retained", identity.Name)); err != nil {
				return err
			}
			if shell.unproven {
				if err := warn(w, paneReason); err != nil {
					return err
				}
			}
			return errors.Join(warnRunningTerminals(w, left), warnStillListed(w, identity.Name, still))
		}}
}

// retireFailedAutoLaunch is native binding::retire_failed_auto_launch
// (binding/operations.rs:1513-1550): a spawn failed before any child
// existed, so only this exact unchanged temporary automatic identity is
// retired with its binding (end_captured_binding, FailedAutomatic), never a
// replacement or a saved identity. A changed or saved entry is left alone;
// unknown host evidence refuses.
func (b bindingCLI) retireFailedAutoLaunch(ctx context.Context, entry bindingEntry) error {
	if entry.identity == nil || entry.binding == nil {
		return nil
	}
	var current bindingEntry
	if err := b.store.Read(ctx, func(tx ports.StoreTx) error {
		identity, err := tx.Identities().FindByID(entry.identity.ID)
		if err != nil || identity == nil {
			return err
		}
		binding, err := tx.Bindings().FindByIdentity(identity.ID)
		current = bindingEntry{identity: identity, binding: binding}
		return err
	}); err != nil {
		return err
	}
	if current.identity == nil || current.identity.Lifetime != core.LifetimeTemporary || !current.identity.AutoNamed ||
		current.binding == nil || !reflect.DeepEqual(*current.binding, *entry.binding) {
		return nil
	}
	state, _ := core.EvaluateBinding(*current.identity, current.binding, b.probePriorBinding(ctx, b.root, *current.binding))
	if state == core.BindingUnknown {
		return errors.New("the failed launch's host could not be observed")
	}
	return b.retireIdentity(ctx, *current.identity, current.binding, state == core.BindingActive)
}

// retireIdentity uses the same exact binding writer for CLI removal and an
// API removal whose host and recorded process have already been checked.
func (b bindingCLI) retireIdentity(ctx context.Context, identity core.Identity, binding *core.Binding, active bool) error {
	err := b.store.Write(ctx, func(tx ports.StoreTx) error {
		now := b.now()
		changed, err := tx.Identities().Retire(identity, binding, true, now)
		// The owner may have recorded the proven-dead child's exit while
		// we probed it. In this same writer accept only that exact successor,
		// never a fresh selection by name, PID or binding ID alone.
		if err == nil && !changed && binding != nil && binding.Session.RuntimeState == "running" &&
			binding.Session.LaunchOwner != nil && binding.Session.Runtime != nil {
			ended := binding.AfterLaunchExit()
			changed, err = tx.Identities().Retire(identity, &ended, true, now)
		}
		if err != nil {
			return err
		}
		if !changed {
			return bindingFailure("IDENTITY_CONFLICT", "The identity's binding changed before it was removed. Nothing was removed.", 5)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if active {
		if _, err := b.clearHostMarker(ctx, *binding, identity); markerClearCleanupFailed(err) {
			return bindingFailure("CLEANUP_ERROR", "Could not clean up command resources. Effects may already have occurred.", 1)
		}
	}
	return nil
}

// markerClearCleanupFailed is native's test of a marker clear that failed
// after the change committed (binding/operations.rs end_captured_binding
// :1252-1265, endpoint.cleanup_failed): the error is the command's only
// when a child's cleanup was not confirmed (host.rs HostError::cleanup_failed
// :362-374: a tmux or process error, or a driver's process error, with a
// failed cleanup). A built-in host's Pty or Evidence error, a driver's
// refusal, a spent deadline whose child was reaped and every other failure
// are not: the change stands, the command reports it, and rm goes on to
// close the member's kept terminal. A marker left behind names a binding
// that no longer exists; native leaves the same marker. Readers resolve
// such a pane as unbound, except plain focus by pane ID, which answers
// FOCUS_CHANGED in Go where native focuses it (a labelled divergence).
func markerClearCleanupFailed(err error) bool {
	return errors.Is(err, process.ErrChildCleanupUnconfirmed)
}

// Native verified_stop::agent_ended guards only a recorded process key.
// A hand-bound pane's foreground command is not a recorded agent runtime.
// A recorded process that provably ended is enough, also when the host does
// not answer.
func (b bindingCLI) checkRemovable(ctx context.Context, identity core.Identity, binding core.Binding, host core.BindingEvidence) *output.Failure {
	recorded := binding.Session.Runtime
	if recorded == nil {
		if host == core.BindingUnknown {
			return hostSilent(identity.Name)
		}
		return nil
	}
	if b.process != nil && recorded.PID > 0 && recorded.PID <= math.MaxInt32 {
		pid := int(recorded.PID)
		if observed, err := b.process(ctx, pid); err == nil {
			switch observed.Match(runtime.Incarnation{PID: pid, Start: recorded.StartIdentity}) {
			case runtime.Alive:
				return bindingFailure("AGENT_RUNNING", fmt.Sprintf("%s's agent is still running; stop it first with "+flavor.Binary+" stop %s or quit it in its pane, then remove. Nothing was removed.", identity.Name, core.CommandWord(string(identity.Name))), 5)
			case runtime.Gone:
				return nil
			}
		}
	}
	if host == core.BindingUnknown {
		return hostSilent(identity.Name)
	}
	return bindingFailure("AGENT_RUNNING", fmt.Sprintf("%s's agent is paused or could not be checked, so TMT cannot tell whether it ended. Nothing was removed.", identity.Name), 5)
}

func hostSilent(name core.Name) *output.Failure {
	return bindingFailure("AGENT_RUNNING", fmt.Sprintf("%s's terminal does not answer, so TMT cannot tell whether its agent ended. Nothing was removed.", name), 5)
}
