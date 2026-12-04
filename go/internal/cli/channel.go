//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func channelUsage(inv invocation) string {
	for _, option := range []string{"binding", "generation"} {
		if inv.has(option) && !core.ValidUUID(inv.options[option]) {
			return fmt.Sprintf("--%s takes the UUID that talk or %s channel inspect printed, not %q.", option, flavor.Binary, inv.options[option])
		}
	}
	return ""
}

func (app application) runChannel(ctx context.Context, root home.Root, inv invocation) output.Report {
	binding, generation := inv.options["binding"], inv.options["generation"]
	if !inv.has("binding") {
		var failure *output.Failure
		binding, failure = app.channelTargetBinding(ctx, root, inv.operands[0])
		if failure != nil {
			return failure
		}
	}
	runner := process.Runner{}
	if inv.path[1] == "inspect" {
		reports, err := channel.InspectEnrollments(ctx, runner, root, binding)
		if err != nil {
			return channelRecoveryFailure(binding, generation, err)
		}
		return channelInspectReport{binding: binding, reports: reports}
	}
	result, err := channel.RecoverEnrollment(ctx, runner, root, binding, generation)
	if err != nil {
		return channelRecoveryFailure(binding, generation, err)
	}
	return channelRecoverReport{result: result}
}

func (app application) channelTargetBinding(ctx context.Context, root home.Root, target string) (binding string, failure *output.Failure) {
	store := app.store
	if store == nil {
		opened, err := storage.Open(ctx, root)
		if errors.Is(err, os.ErrPermission) {
			return "", identityStorageNotWritable(root, "Nothing changed; retrying the identical command is safe.")
		}
		if err != nil {
			return "", bindingFailure("IDENTITY_ERROR", "Could not open identity storage.", 1)
		}
		defer func() {
			if err := opened.Close(); err != nil && failure == nil {
				failure = bindingFailure("CLEANUP_ERROR", "Could not clean up command resources. Effects may already have occurred.", 1)
			}
		}()
		store = opened
	}
	var entry bindingEntry
	var direct bool
	paneID := core.TargetText(target)
	paneHost, _ := (core.HostTargets{}).PaneIDHost(paneID)
	// Native names::is_pane_target reads every approved host's target syntax;
	// an external host's pane IDs alone stay names (host.rs is_target).
	approvals := host.ReadExternalApprovals(root)
	err := store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		direct, err = approvals.Targets().AddressesPane(tx.Identities(), target)
		if err != nil {
			return err
		}
		if !direct {
			entry, err = readBindingEntry(tx, target, core.HostTargets{})
		} else if paneHost == "pty" {
			entry, err = readPTYBindingEntry(tx, paneID)
		}
		return err
	})
	if err != nil {
		return "", checkIdentityFailure(err)
	}
	if direct && paneHost != "pty" {
		if name := approvals.TargetHost(paneID); name != "" {
			return channelExternalTargetBinding(ctx, root, store, approvals, name, target)
		}
		return app.channelPaneBinding(ctx, store, target)
	}
	if entry.identity == nil || entry.binding == nil {
		if direct {
			return "", bindingPaneMissing(target)
		}
		return "", channelMissingTarget(target, entry.identity != nil)
	}
	switch entry.binding.Server.Host {
	case "tmux":
		if app.tmux == nil {
			return "", checkEndpointFailure()
		}
		client, err := app.tmux()
		if err != nil {
			return "", checkEndpointFailure()
		}
		probe, err := client.ProbeBindings(ctx, entry.binding.Server, []string{entry.binding.PaneID})
		if err != nil || probe.State == core.EndpointProbeUnknown {
			return "", checkEndpointFailure()
		}
		return channelReconciledName(ctx, store, entry, probe, target)
	case "pty":
		// NOT PORTED (CLI-24): native current_presence reconciles a pty
		// binding against its supervisor snapshot; Go reads terminal state
		// and never repairs the row here.
		if _, err := pty.ReadTerminalState(ctx, root, *entry.identity, *entry.binding); err != nil {
			return "", checkEndpointFailure()
		}
	default:
		// Native target.rs resolve_identity observes the binding through its
		// approved host driver before naming the enrollment.
		probe, err := host.ProbeExternalBinding(ctx, root, process.Runner{}, *entry.binding)
		if errors.Is(err, host.ErrDriverUnavailable) {
			return "", externalRecipientUnavailable(entry.binding.Server.Host)
		}
		if err != nil {
			return "", externalEndpointFailure(err, &entry.binding.Server)
		}
		if probe.State == core.EndpointProbeUnknown {
			return "", checkEndpointFailure()
		}
		return channelReconciledName(ctx, store, entry, probe, target)
	}
	err = store.Read(ctx, func(tx ports.StoreTx) error {
		var fresh bindingEntry
		var err error
		if direct {
			fresh, err = readPTYBindingEntry(tx, paneID)
		} else {
			fresh, err = readBindingEntry(tx, target, core.HostTargets{})
		}
		if err == nil && !sameBindingEntryForCLI(entry, fresh) {
			return channelMissingTarget(target, fresh.identity != nil)
		}
		return err
	})
	if err != nil {
		return "", checkIdentityFailure(err)
	}
	return string(entry.binding.ID), nil
}

func (app application) channelPaneBinding(ctx context.Context, store ports.Store, target string) (string, *output.Failure) {
	if app.tmux == nil {
		return "", checkEndpointFailure()
	}
	client, err := app.tmux()
	if err != nil {
		return "", checkEndpointFailure()
	}
	var socket string
	lookup := app.caller.lookup
	if lookup == nil {
		lookup = invoke.LookupEnv
	}
	if claim, failure := resolveCallerClaim(ctx, lookup, app.caller.discover); failure == nil {
		socket = claim.pane.Server
	}
	pane, err := client.ResolvePane(ctx, socket, core.TargetText(target))
	if errors.Is(err, tmux.ErrPaneNotFound) {
		return "", bindingPaneMissing(target)
	}
	if err != nil {
		return "", checkEndpointFailure()
	}
	entry, direct, failure := focusSelection(ctx, store, pane.PaneID)
	if failure != nil {
		return "", failure
	}
	seen, failure := focusTarget(ctx, store, client, pane.Server, pane.PaneID, entry, direct)
	if failure != nil {
		return "", failure
	}
	if seen.Pane != pane {
		return "", checkEndpointFailure()
	}
	if seen.Marker == nil {
		return "", channelUnboundPane(target)
	}
	return string(seen.Marker.BindingID), nil
}

func channelUnboundPane(target string) *output.Failure {
	failure := bindingFailure("BINDING_NOT_FOUND", fmt.Sprintf("'%s' has no binding, so it names no channel enrollment.", target), 3)
	failure.Suggestion = "Use --binding with the binding ID a talk error printed."
	return failure
}

// channelExternalTargetBinding is native target.rs resolve for a target in an
// approved external host's syntax: Host::for_target, resolve_servers and
// resolve_target, then binding::pane_presence (tmt-core
// binding/observation.rs:217-257). Presence snapshots the pane on the
// resolved server, keys that server by its observed incarnation through the
// host_servers record (storage/host_servers.rs host_server_id), and names the
// binding recorded for this host, pane and server only while it is active.
func channelExternalTargetBinding(ctx context.Context, root home.Root, store ports.Store, approvals host.ExternalApprovals,
	name, target string,
) (string, *output.Failure) {
	runner := process.Runner{}
	resolved, err := approvals.ResolveTarget(ctx, runner, name, core.TargetText(target))
	if errors.Is(err, host.ErrDriverUnavailable) {
		// The recorded syntax outlives a drifted executable; native
		// resolve_servers then gets HostError::Unavailable (host.rs:422).
		return "", bindingFailure("RECONCILIATION_FAILED", "Host driver "+name+" is not installed.", 1)
	}
	if err != nil {
		return "", externalEndpointFailure(err, nil)
	}
	if resolved.PaneID == "" {
		return "", bindingPaneMissing(target)
	}
	seen, err := host.DiscoverExternal(ctx, root, runner, name, resolved.Socket, resolved.PaneID)
	if err != nil {
		return "", externalEndpointFailure(err, nil)
	}
	if seen.Source != "ok" || seen.Truncated || seen.Socket != resolved.Socket {
		return "", checkEndpointFailure()
	}
	if len(seen.Candidates) != 1 || seen.Candidates[0].ID != resolved.PaneID {
		return "", bindingPaneMissing(target)
	}
	recorder, ok := store.(externalServerRecorder)
	if !ok {
		return "", checkEndpointFailure()
	}
	serverID, err := recorder.HostServerID(ctx, storage.HostServerIncarnation{Host: name, SocketPath: seen.Socket,
		ServerPID: seen.Server.PID, ServerStartTime: seen.Server.StartIdentity}, uint64(wallClock{}.NowMs()))
	if err != nil {
		return "", checkEndpointFailure()
	}
	read := func() (bindingEntry, error) {
		var entry bindingEntry
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			bindings, err := tx.Bindings().List()
			if err != nil {
				return err
			}
			for _, binding := range bindings {
				if binding.Server.Host == name && binding.PaneID == resolved.PaneID && binding.Server.ID == serverID {
					entry.binding = &binding
					entry.identity, err = tx.Identities().FindByID(binding.IdentityID)
					return err
				}
			}
			return nil
		})
		return entry, err
	}
	entry, err := read()
	if err != nil {
		return "", checkIdentityFailure(err)
	}
	if entry.identity == nil || entry.binding == nil {
		return "", channelUnboundPane(target)
	}
	probe, err := host.ProbeExternalBinding(ctx, root, runner, *entry.binding)
	if err != nil {
		return "", externalEndpointFailure(err, nil)
	}
	if probe.State == core.EndpointProbeUnknown {
		return "", checkEndpointFailure()
	}
	reconciled, err := channelReconcile(ctx, store, entry, probe)
	if err != nil {
		return "", checkIdentityFailure(err)
	}
	if reconciled.state != core.BindingActive || reconciled.entry.binding == nil {
		return "", channelUnboundPane(target)
	}
	return string(reconciled.entry.binding.ID), nil
}

// channelReconcile is native binding/observation.rs reconcile_observed for a
// channel target: in one write it re-reads the identity, applies the scoped
// probe of that binding's own pane only to the unchanged row or a row it
// shows active, and repairs that row like reconcile (touch when active,
// retire a lost temporary identity, detach a lost or mismatched binding).
func channelReconcile(ctx context.Context, store ports.Store, observed bindingEntry, probe core.EndpointProbe) (reconciledBinding, error) {
	var reconciled reconciledBinding
	err := store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		reconciled, err = reconcileListedBinding(tx, observed, probe, uint64(wallClock{}.NowMs()))
		return err
	})
	return reconciled, err
}

// channelReconciledName is native target.rs resolve_identity after
// current_identity_presence: an active row names its binding; otherwise the
// committed record decides between "is not active" and "was not found".
func channelReconciledName(ctx context.Context, store ports.Store, entry bindingEntry, probe core.EndpointProbe, target string) (string, *output.Failure) {
	reconciled, err := channelReconcile(ctx, store, entry, probe)
	if err != nil {
		return "", checkIdentityFailure(err)
	}
	if reconciled.state == core.BindingActive && reconciled.entry.binding != nil {
		return string(reconciled.entry.binding.ID), nil
	}
	return "", channelMissingTarget(target, reconciled.entry.identity != nil)
}

// externalEndpointFailure is native binding_error.rs endpoint_failure for an
// external host's error: a driver refusal reads as HostError::Refused
// Display. A named recipient adds target.rs recipient_failure's
// restore-access suggestion; a target in host syntax does not (target.rs
// resolve, pane branch). An external host never denies socket permission
// (host.rs socket_permission_denied), so socket_failure does not apply.
// NOT PORTED (CLI-24): HostError Display for driver process, decode, trust
// and evidence errors.
func externalEndpointFailure(err error, recipient *core.ServerEvidence) *output.Failure {
	var refusal *host.DriverRefusal
	if !errors.As(err, &refusal) {
		return checkEndpointFailure()
	}
	failure := bindingFailure("RECONCILIATION_FAILED", refusal.HostText(), 1)
	if recipient != nil {
		failure.Suggestion = fmt.Sprintf("Restore access to the %s server at '%s' and retry this command.", recipient.Host, recipient.Socket)
	}
	return failure
}

// externalRecipientUnavailable is native target.rs recipient_failure for an
// external host whose driver is unavailable or not approved.
func externalRecipientUnavailable(name string) *output.Failure {
	failure := bindingFailure("RECONCILIATION_FAILED",
		fmt.Sprintf("Host driver '%s' is unavailable or not approved. No pane input occurred.", name), 1)
	failure.Suggestion = "Run " + flavor.Binary + " driver install <driver-path> to review and approve the driver, then retry this command."
	return failure
}

func channelMissingTarget(target string, inactive bool) *output.Failure {
	failure := identityMissing(target)
	if inactive {
		failure = inactiveCheckTarget(target)
	}
	failure.Suggestion = "An enrollment outlives its binding: use --binding with the ID a talk error printed."
	return failure
}

type channelInspectReport struct {
	binding string
	reports []channel.EnrollmentReport
}

func (r channelInspectReport) ExitStatus() int            { return 0 }
func (r channelInspectReport) HumanStream() output.Stream { return output.Stdout }

func (r channelInspectReport) JSON() any {
	enrollments := make([]map[string]any, 0, len(r.reports))
	for _, report := range r.reports {
		var pane any
		if report.Pane != nil {
			pane = map[string]any{
				"host": report.Pane.Host, "serverId": report.Pane.ServerID, "socketPath": report.Pane.SocketPath,
				"paneId": report.Pane.PaneID, "panePid": report.Pane.PanePID,
			}
		}
		enrollments = append(enrollments, map[string]any{
			"driver": report.Driver, "record": report.Record, "identityId": report.IdentityID,
			"generation": report.Generation, "state": report.State, "pane": pane,
			"processes": report.Processes, "foregroundRecorded": report.ForegroundRecorded, "verification": report.Verification,
			"removes": report.Removes, "keeps": report.Keeps, "recover": report.Recover,
		})
	}
	return map[string]any{"bindingId": r.binding, "enrollments": enrollments}
}

func (r channelInspectReport) Human(w io.Writer) error {
	if len(r.reports) == 0 {
		_, err := fmt.Fprintf(w, "No channel enrollment is recorded for binding %s.\n", r.binding)
		return err
	}
	for _, report := range r.reports {
		if err := writeChannelEnrollment(w, r.binding, report); err != nil {
			return err
		}
	}
	return nil
}

func writeChannelEnrollment(w io.Writer, binding string, report channel.EnrollmentReport) error {
	identity, pane := "-", "not recorded"
	if report.IdentityID != nil {
		identity = *report.IdentityID
	}
	if report.Pane != nil {
		pane = fmt.Sprintf("%s on %s (pane process %d)", report.Pane.PaneID, report.Pane.SocketPath, report.Pane.PanePID)
	}
	fields := []clistyle.DetailField{
		{Label: "binding", Value: binding}, {Label: "identity", Value: identity},
		{Label: "generation", Value: report.Generation}, {Label: "state", Value: string(report.State)},
		{Label: "pane", Value: pane},
	}
	for _, process := range report.Processes {
		fields = append(fields, clistyle.DetailField{
			Label: channelRoleLabel(process.Role),
			Value: fmt.Sprintf("pid %d, started %s: %s", process.PID, process.Start, process.State),
		})
	}
	if !report.ForegroundRecorded {
		fields = append(fields, clistyle.DetailField{Label: "foreground", Value: "not recorded"})
	}
	fields = append(fields, clistyle.DetailField{Label: "record", Value: report.Record})
	if len(report.Removes) > 1 {
		fields = append(fields, clistyle.DetailField{Label: "also removes", Value: strings.Join(report.Removes[1:], ", ")})
	}
	if len(report.Keeps) != 0 {
		fields = append(fields, clistyle.DetailField{Label: "keeps", Value: strings.Join(report.Keeps, ", ")})
	}
	fields = append(fields, clistyle.DetailField{Label: "verify", Value: report.Verification})
	term := outputTerminal(w)
	if err := clistyle.WriteDetail(w, term, report.Driver+" channel enrollment", fields); err != nil {
		return err
	}
	hint := "Retry when its processes can be observed; recovery refuses until then."
	switch {
	case report.State == channel.EnrollmentRunning:
		hint = "It is in use, so there is nothing to recover."
	case report.State == channel.EnrollmentUnconfirmed && report.Recover != nil:
		hint = "After checking the pane: " + *report.Recover
	case report.State == channel.EnrollmentEnded && report.Recover != nil:
		hint = "Recover it with: " + *report.Recover
	}
	return clistyle.WriteHint(w, term, hint)
}

type channelRecoverReport struct{ result channel.RecoveryResult }

func (r channelRecoverReport) ExitStatus() int            { return 0 }
func (r channelRecoverReport) HumanStream() output.Stream { return output.Stdout }
func (r channelRecoverReport) JSON() any                  { return r.result }

func (r channelRecoverReport) Human(w io.Writer) error {
	result := r.result
	if !result.Recovered {
		_, err := fmt.Fprintf(w, "No channel enrollment is recorded for binding %s; nothing to recover.\n", result.BindingID)
		return err
	}
	term := outputTerminal(w)
	if err := clistyle.WriteSuccess(w, term, fmt.Sprintf("Recovered the %s channel enrollment %s of binding %s", result.Driver, result.Generation, result.BindingID)); err != nil {
		return err
	}
	for _, path := range result.Removed {
		if _, err := fmt.Fprintf(w, "  removed  %s\n", path); err != nil {
			return err
		}
	}
	if result.Kept != nil && len(*result.Kept) != 0 {
		return clistyle.WriteWarning(w, term, "Left in place: "+strings.Join(*result.Kept, ", "),
			"Nothing proves these unused; remove them yourself only after checking.")
	}
	return nil
}

func channelRoleLabel(role string) string {
	if role == "launchOwner" {
		return "launch owner"
	}
	return role
}

func channelRecoveryFailure(binding, generation string, err error) *output.Failure {
	var invalid *channel.EvidenceError
	if errors.As(err, &invalid) {
		return bindingFailure("CHANNEL_ENROLLMENT_INVALID", invalid.Error(), 1)
	}
	var refusal *channel.RecoveryRefusal
	if !errors.As(err, &refusal) || refusal.Report == nil {
		return bindingFailure("CHANNEL_RECOVERY_FAILED", "Recovery could not finish.", 1)
	}
	report := refusal.Report
	named := fmt.Sprintf("The %s enrollment %s of binding %s", report.Driver, report.Generation, binding)
	inspect := flavor.Binary + " channel inspect --binding " + binding
	var failure *output.Failure
	switch {
	case refusal.OtherGeneration:
		failure = bindingFailure("CHANNEL_ENROLLMENT_CHANGED",
			fmt.Sprintf("Binding %s's %s enrollment is generation %s, not %s. Nothing was removed.", binding, report.Driver, report.Generation, generation), 1)
		failure.Suggestion = "Check it with: " + inspect
	case errors.Is(err, channel.ErrEnrollmentChanged):
		failure = bindingFailure("CHANNEL_ENROLLMENT_CHANGED", named+" changed while it was checked. Nothing was removed.", 1)
		failure.Suggestion = "Check it again with: " + inspect
	case errors.Is(err, channel.ErrEnrollmentLive):
		failure = bindingFailure("CHANNEL_ENROLLMENT_LIVE", named+" is in use: "+channelProcessLabel(*report, "running")+" is running. Nothing was removed.", 1)
		failure.Suggestion = "Recovery never stops a process; it applies only after that launch has ended."
	case errors.Is(err, channel.ErrEnrollmentUnverifiable):
		failure = bindingFailure("CHANNEL_ENROLLMENT_UNVERIFIABLE", named+": "+channelProcessLabel(*report, "unobservable")+" cannot be observed, so it cannot be proven gone. Nothing was removed.", 1)
		failure.Suggestion = "Retry; recovery refuses until every recorded process can be observed."
	default:
		failure = bindingFailure("CHANNEL_RECOVERY_FAILED", fmt.Sprintf("Recovery could not finish at %s.", refusal.Path), 1)
		failure.Suggestion = "Running the same command again is safe."
	}
	return failure
}

func channelProcessLabel(report channel.EnrollmentReport, state string) string {
	for _, process := range report.Processes {
		if process.State == state {
			return fmt.Sprintf("its %s (pid %d)", channelRoleLabel(process.Role), process.PID)
		}
	}
	return "a recorded process"
}
