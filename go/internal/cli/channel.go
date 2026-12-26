//go:build darwin || linux

package cli

import (
	"context"
	"encoding/json/jsontext"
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
			return "", storeOpenFailure(err, bindingFailure("IDENTITY_ERROR", "Could not open identity storage.", 1))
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
			entry, err = readBindingEntry(tx, target, approvals.Targets())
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
		return app.channelPaneBinding(ctx, root, store, target)
	}
	if entry.identity == nil || entry.binding == nil {
		if direct {
			return "", bindingPaneMissing(target)
		}
		return "", channelMissingTarget(target, entry.identity != nil)
	}
	switch entry.binding.Server.Host {
	case "tmux":
		// Native target.rs resolve_identity, the call check makes: the
		// server's current_snapshot (checkListing), which has no death
		// probe, so a command that fails is the error whatever became of
		// the socket or the recorded server; recipient_failure (:171-197)
		// words it with the server to restore. Only a snapshot that
		// answered is reconciled.
		if app.tmux == nil {
			return "", checkEndpointFailure()
		}
		probe, err := app.checkListing(ctx, *entry.binding, ports.PaneRef{Server: entry.binding.Server.Socket, PaneID: entry.binding.PaneID})
		if err != nil {
			return "", recipientEndpointFailure(ctx, entry.binding.Server, err)
		}
		if probe.State != core.EndpointProbeLive {
			return "", checkEndpointFailure()
		}
		return channelReconciledName(ctx, root, store, entry, probe, target)
	case "pty":
		// Native current_name_presence: the supervisor's snapshot, then
		// reconcile_observed; a snapshot error repairs nothing.
		probe, err := pty.SnapshotMember(ctx, root, *entry.binding)
		if err != nil {
			return "", builtInEndpointFailure(err, &entry.binding.Server, checkEndpointFailure())
		}
		return channelReconciledName(ctx, root, store, entry, probe, target)
	default:
		// Native target.rs resolve_identity observes the binding through its
		// approved host driver before naming the enrollment, and keeps a
		// returned pane whose process start could not be sampled.
		probe, err := host.SnapshotExternalBinding(ctx, root, process.Runner{}, *entry.binding)
		if errors.Is(err, host.ErrDriverUnavailable) {
			return "", externalRecipientUnavailable(entry.binding.Server.Host)
		}
		if err != nil {
			return "", externalEndpointFailure(err, &entry.binding.Server)
		}
		if probe.State == core.EndpointProbeUnknown {
			return "", checkEndpointFailure()
		}
		return channelReconciledName(ctx, root, store, entry, probe, target)
	}
}

func (app application) channelPaneBinding(ctx context.Context, root home.Root, store ports.Store, target string) (string, *output.Failure) {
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
	if failure := paneLookupFailure(ctx, socket, target, err); failure != nil {
		return "", failure
	}
	entry, direct, failure := focusSelection(ctx, store, pane.PaneID)
	if failure != nil {
		return "", failure
	}
	seen, failure := focusTarget(ctx, root, store, client, pane.Server, pane.PaneID, entry, direct)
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

// channelExternalTargetBinding names the active binding of a target in an
// approved external host's syntax; a live pane without one has no channel
// enrollment (native channel_command.rs binding).
func channelExternalTargetBinding(ctx context.Context, root home.Root, store ports.Store, approvals host.ExternalApprovals,
	name, target string,
) (string, *output.Failure) {
	presence, failure := resolveExternalTarget(ctx, root, store, approvals, name, target)
	if failure != nil {
		return "", failure
	}
	if presence.active.binding == nil {
		return "", channelUnboundPane(target)
	}
	return string(presence.active.binding.ID), nil
}

// channelReconciledName is native target.rs resolve_identity after
// current_identity_presence: an active row names its binding; otherwise the
// committed record decides between "is not active" and "was not found".
func channelReconciledName(ctx context.Context, root home.Root, store ports.Store, entry bindingEntry, probe core.EndpointProbe, target string) (string, *output.Failure) {
	reconciled, err := reconcileTargetEntry(ctx, root, store, entry, probe)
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
// A driver's process or decode failure reads as its HostError::Driver
// Display the same way (host.DriverFailure.HostText), as do an untrusted
// driver (CallError::Untrusted) and Core's contradicting evidence
// (HostError::Evidence).
// HostError::ServerIds is rendered where the server is recorded
// (recordExternalServer); HostError::Process is raised only by native
// host/nested.rs caller ancestry and host/pty.rs, never on this path.
func externalEndpointFailure(err error, recipient *core.ServerEvidence) *output.Failure {
	var driver *host.DriverFailure
	if !errors.As(err, &driver) || driver.HostText() == "" {
		return checkEndpointFailure()
	}
	failure := bindingFailure("RECONCILIATION_FAILED", driver.HostText(), 1)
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
	failure.Suggestion = "Run " + flavor.Binary + " approve to review what waits for you, or " + flavor.Binary + " driver install <driver-path> for a driver that it does not list, then retry this command."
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
	// Native channel_command.rs report_document (:330-356) and :424.
	enrollments := make([]jsontext.Value, 0, len(r.reports))
	for _, report := range r.reports {
		var pane any
		if report.Pane != nil {
			pane = (&orderedDocument{}).put("host", report.Pane.Host).put("serverId", report.Pane.ServerID).
				put("socketPath", report.Pane.SocketPath).put("paneId", report.Pane.PaneID).put("panePid", report.Pane.PanePID)
		}
		enrollment := (&orderedDocument{}).put("driver", report.Driver).put("record", report.Record).
			put("identityId", report.IdentityID).put("generation", report.Generation).put("state", report.State).
			put("pane", pane).put("processes", report.Processes).put("foregroundRecorded", report.ForegroundRecorded).
			put("verification", report.Verification).put("removes", report.Removes).put("keeps", report.Keeps).
			put("recover", report.Recover)
		enrollments = append(enrollments, enrollment.value())
	}
	return (&orderedDocument{}).put("bindingId", r.binding).put("enrollments", enrollments).value()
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
