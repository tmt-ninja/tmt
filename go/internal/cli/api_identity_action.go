//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/workspace"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func (app application) apiIdentityAction(root home.Root) api.IdentityActionExecution {
	return func(ctx context.Context, store *storage.Storage, action api.IdentityAction) (any, *api.Fault) {
		var identity *core.Identity
		var binding *core.Binding
		var resume *core.ResumeSnapshot
		err := store.Read(ctx, func(tx ports.StoreTx) error {
			var err error
			identity, err = tx.Identities().FindByID(action.ID)
			if err != nil || identity == nil || string(identity.Name) != action.ExpectedName {
				return err
			}
			binding, err = tx.Bindings().FindByIdentity(action.ID)
			if err != nil || binding == nil || !action.Stop {
				return err
			}
			resume, err = tx.Bindings().ReadResume(action.ID)
			return err
		})
		if err != nil {
			return nil, identityActionUnavailable(nil)
		}
		result := &identityActionResult{Outcome: "not-found", IdentityID: action.ID}
		if identity == nil {
			return result, nil
		}
		name := identity.Name
		result.Name = &name
		if string(identity.Name) != action.ExpectedName {
			result.Outcome = "conflict"
			return result, nil
		}
		binder := newBindingCLI(store, nil)
		// The shared writer clears a built-in member through its supervisor
		// under this state root, as CLI rm does.
		binder.root = root
		if action.Stop {
			if action.Agent != nil && (binding == nil || !agentOf(*binding).Same(*action.Agent)) {
				result.Outcome = "conflict"
				return result, nil
			}
			if action.Check {
				result.Outcome = "not-running"
				if binding != nil {
					result.Outcome, result.Agent = "running", agentOf(*binding)
				}
				return result, nil
			}
			app.store = store
			stopped, fault := app.stopIdentityAPI(ctx, root, binder, action, *identity, binding, resume, result)
			if !action.Remove || fault != nil && len(fault.Programs) != 0 { // A remove would end them too.
				return stopped, fault
			}
			return removeStoppedAPI(ctx, root, binder, *identity, binding, result, fault, action.Seen)
		}
		if action.Anyway != nil {
			return removeAnywayAPI(ctx, binder, *identity, *action.Anyway, result)
		}
		return removeIdentityAPI(ctx, root, binder, *identity, binding, result, nil)
	}
}

// removeStoppedAPI removes the member right after its stop, in the same call, so
// that nobody who goes away in between leaves a member that is only stopped. The
// remove decides by its own proof: it also takes out one whose agent ended
// although the stop could not say so. A refusal keeps the stop's reason, unless
// only the programs in the member's shell are left to ask about. A member
// that got another terminal or agent meanwhile stays.
func removeStoppedAPI(ctx context.Context, root home.Root, binder bindingCLI, identity core.Identity,
	asked *core.Binding, result *identityActionResult, stopFault *api.Fault, seen []string,
) (any, *api.Fault) {
	var binding *core.Binding
	if err := binder.store.Read(ctx, func(tx ports.StoreTx) error {
		var err error
		binding, err = tx.Bindings().FindByIdentity(identity.ID)
		return err
	}); err != nil {
		return nil, identityActionUnavailable(nil)
	}
	if binding != nil && (asked == nil || !agentOf(*binding).Same(*agentOf(*asked))) {
		return nil, &api.Fault{Code: "IDENTITY_CONFLICT", Message: fmt.Sprintf("%s got another agent or terminal meanwhile. Nothing was removed.", identity.Name)}
	}
	left := result.TerminalsLeft
	removed, fault := removeIdentityAPI(ctx, root, binder, identity, binding, result, seen)
	if result.TerminalsLeft == nil {
		result.TerminalsLeft = left
	}
	if fault != nil && stopFault != nil {
		if len(fault.Programs) != 0 {
			fault.Signalled = stopFault.Signalled
			return nil, fault
		}
		stopFault.Agent = fault.Agent
		return nil, stopFault
	}
	return removed, fault
}

func identityActionUnavailable(signalled *bool) *api.Fault {
	return &api.Fault{Code: "API_UNAVAILABLE", Signalled: signalled,
		Message: "Operation could not be confirmed. For a write, inspect its operation receipt or current revision before retrying."}
}

func (app application) stopIdentityAPI(ctx context.Context, root home.Root, binder bindingCLI, action api.IdentityAction,
	identity core.Identity, binding *core.Binding, resume *core.ResumeSnapshot, result *identityActionResult,
) (any, *api.Fault) {
	if binding == nil {
		result.Outcome = "not-running"
		return result, nil
	}
	report, fence := app.verifiedStop(ctx, root, binder, action.Close, identity, binding, resume, nil, nil, stopChoice{now: action.Now, seen: action.Seen})
	signalled := fence != nil && fence.signalled
	switch report := report.(type) {
	case stopReport:
		reportStopAPI(result, report)
		return result, nil
	case *output.Failure:
		if report.Code == "IDENTITY_ERROR" {
			return nil, identityActionUnavailable(&signalled)
		}
		fault := &api.Fault{Code: report.Code, Message: report.Message, Signalled: &signalled}
		if fence != nil {
			fault.Programs, fault.Seen = fence.programs, fence.seen
		}
		return nil, fault
	default:
		return nil, identityActionUnavailable(&signalled)
	}
}

// verifiedStop is native verified_stop identity.rs stop_identity, shared by
// tmt stop and identity.stop: the remembered session and its registered
// driver, the binding's proven ownership and exact recorded session, then the
// verified stop. The fence it returns records whether a signal was sent.
func (app application) verifiedStop(ctx context.Context, root home.Root, binder bindingCLI, closePane bool,
	identity core.Identity, binding *core.Binding, resume *core.ResumeSnapshot, waiting func(), once *stopOnce, choice stopChoice,
) (output.Report, *stopAPIFence) {
	if binding == nil {
		stopped := stopReport{Identity: stopIdentity{ID: identity.ID, Name: identity.Name}, Outcome: "not_running"}
		if closePane {
			stopped.Pane = "none"
		}
		if once == nil {
			stopped.StillListed = takeOut(ctx, root, identity.ID, identity.Name)
		}
		return stopped, nil
	}
	// TMT's own launcher proves a program that never recorded a conversation.
	// A restart uses that path only before the first provider conversation.
	launched := resume != nil && binding.Session.ProviderSessionID == nil &&
		binding.Session.Runtime != nil && binding.Session.LaunchOwner != nil &&
		(once == nil || resume.Selected == nil && binding.Session.PlainProgram == nil)
	if !launched && (resume == nil || resume.Selected == nil) {
		return stopRefusal("RESUME_UNAVAILABLE", stopNoRememberedSession), nil
	}
	saved := resume.Selected
	if !launched && !saved.Driver.HasNativeResumeRuntime() {
		return stopRefusal("RESUME_UNSUPPORTED", fmt.Sprintf("The %s driver is not registered; no agent was stopped.", saved.Driver)), nil
	}
	probe := func(ctx context.Context) core.BindingEvidence {
		return lifecycleBindingEvidence(ctx, root, binder, identity, *binding)
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	state := probe(probeCtx)
	cancel()
	if state != core.BindingActive && state != core.BindingEndpointLost {
		return stopRefusal("RUNTIME_CONFLICT", fmt.Sprintf("%s's terminal does not answer, or it belongs to somebody else now.", identity.Name)), nil
	}
	if !launched && (binding.Session.Runtime == nil || binding.Session.ProviderSessionID == nil || *binding.Session.ProviderSessionID != saved.ProviderSession) {
		return stopRefusal("RESUME_UNAVAILABLE", fmt.Sprintf(stopUnsure, identity.Name)), nil
	}
	fence := &stopAPIFence{resume: *resume, evidence: probe, root: root, waiting: waiting, once: once, launched: launched, now: choice.now, seen: choice.seen}
	report := app.stopWithAuxiliaryCleanup(ctx, root, closePane, identity, binding, fence)
	if stopped, ok := report.(stopReport); ok && once == nil {
		stopped.StillListed = takeOut(ctx, root, identity.ID, identity.Name)
		return stopped, fence
	}
	return report, fence
}

// takeOut calls off a start that still waits, and keeps every later restore from starting a member that a person took
// out. It answers the lists that could not be written.
func takeOut(ctx context.Context, root home.Root, id core.IdentityID, name core.Name) []string {
	var left []string
	if err := workspace.CallOffStarts(root, id, name); err != nil {
		left = append(left, filepath.Join(root.Dir, "starting"))
	}
	err := workspace.ForgetMember(context.WithoutCancel(ctx), root, id, uint64(wallClock{}.NowMs()))
	var kept *workspace.TakenOutError
	if errors.As(err, &kept) {
		return append(left, kept.Files...)
	}
	if err != nil {
		return append(left, filepath.Join(root.Dir, "workspace"))
	}
	return left
}

func warnStillListed(w io.Writer, name core.Name, files []string) error {
	if len(files) == 0 {
		return nil
	}
	return warn(w, fmt.Sprintf("the next restore may start %s again, because this could not be written: %s", name, strings.Join(files, ", ")))
}

func reportStopAPI(result *identityActionResult, report stopReport) {
	result.Outcome = strings.ReplaceAll(report.Outcome, "_", "-")
	if report.Pane != "" && report.Pane != "none" {
		result.Pane = report.Pane
	}
	if report.PaneReason != "" {
		result.PaneReason = report.PaneReason
	}
	result.StillListed = report.StillListed
	if len(report.TerminalsLeft) != 0 {
		result.TerminalsLeft = report.TerminalsLeft
	}
}

func lifecycleBindingEvidence(ctx context.Context, root home.Root, binder bindingCLI, identity core.Identity, binding core.Binding) core.BindingEvidence {
	var probe core.EndpointProbe
	switch binding.Server.Host {
	case "pty":
		if state, err := pty.ReadTerminalState(ctx, root, identity, binding); err == nil {
			probe = state.Probe
		}
	case "tmux":
		probe = binder.recordedProbe(ctx, binding)
	default:
		// A returned pane whose process start could not be sampled is kept,
		// as native's observation keeps it: read as lost, remove would leave
		// the driver's marker on a live pane and stop would report the pane
		// gone.
		probe, _ = host.SnapshotExternalBinding(ctx, root, process.Runner{}, binding)
	}
	evidence, _ := core.EvaluateBinding(identity, &binding, probe)
	return evidence
}

func removeIdentityAPI(ctx context.Context, root home.Root, binder bindingCLI, identity core.Identity,
	binding *core.Binding, result *identityActionResult, seen []string,
) (any, *api.Fault) {
	cleanupCtx := ctx
	if binding != nil {
		binder.settleEnded(ctx, root, *binding)
	}
	// A host that does not answer uses up its own time, not that of the rest.
	probeCtx, stopProbe := context.WithTimeout(ctx, 3*time.Second)
	defer stopProbe()
	active := false
	if binding != nil {
		var evidence core.BindingEvidence
		if binding.Server.Host == "pty" {
			// Native remove_entry evaluates the host snapshot even when its
			// verified supervisor reports no marker. A supervisor proven gone
			// (a stop closed the terminal) is a lost endpoint, not an
			// unobservable one.
			probe, _, _ := pty.ProbeMember(probeCtx, root, *binding)
			evidence, _ = core.EvaluateBinding(identity, binding, probe)
		} else {
			evidence = lifecycleBindingEvidence(probeCtx, root, binder, identity, *binding)
		}
		active = evidence == core.BindingActive
		stopProbe()
		ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		failure := binder.checkRemovable(ctx, identity, *binding, evidence)
		cancel()
		if failure != nil {
			return nil, &api.Fault{Code: failure.Code, Message: failure.Message, Agent: agentOf(*binding)}
		}
		left, err := binder.shellPrograms(cleanupCtx, identity, *binding, active)
		if !active && len(left.programs) != 0 {
			failure := silentShell(identity.Name, left.programs)
			return nil, &api.Fault{Code: failure.Code, Message: failure.Message, Agent: agentOf(*binding), Programs: left.programs}
		}
		if left.unproven {
			result.Pane, result.PaneReason = "kept", terminalStaysOpen(identity.Name)
		}
		if active || err != nil { // The remove closes a terminal that answers.
			yes := &stopAPIFence{seen: seen}
			if failure := yes.mayEnd(identity.Name, left.programs, left.seen, err); failure != nil {
				fault := &api.Fault{Code: failure.Code, Message: failure.Message, Programs: yes.programs, Seen: yes.seen}
				if err != nil { // Only an anyway can go on.
					fault.Agent = agentOf(*binding)
				}
				return nil, fault
			}
		}
	}
	// Native remove_by_id clears an active marker through the binding's own
	// host: the shared writer does tmux and a built-in member's supervisor;
	// an external host's driver clears right after, as before.
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	onHost := binding != nil && (binding.Server.Host == "tmux" || binding.Server.Host == "pty")
	if err := binder.retireIdentity(ctx, identity, binding, active && onHost); err != nil {
		var failure *output.Failure
		if errors.As(err, &failure) && failure.Code == "IDENTITY_CONFLICT" {
			return nil, &api.Fault{Code: failure.Code, Message: failure.Message}
		}
		return nil, identityActionUnavailable(nil)
	}
	cancel()
	if active && binding != nil && !onHost {
		_ = host.ClearExternalBinding(cleanupCtx, root, process.Runner{}, *binding)
	}
	// Native close_kept_terminal: the member's extra terminals, then
	// host::close_removed_member for a binding observed active (advisory).
	if left := pty.CloseOwnedAuxiliaries(cleanupCtx, root, identity.ID); len(left) != 0 {
		result.TerminalsLeft = left
	}
	if active && binding.Server.Host == "pty" {
		_ = pty.CloseRemovedMember(cleanupCtx, root, *binding)
	}
	result.StillListed = takeOut(cleanupCtx, root, identity.ID, identity.Name)
	result.Outcome = "removed"
	return result, nil
}

// identityActionResult is native api/identities.rs stop and remove outcome
// order: outcome, identityId, name, then terminalsLeft, pane and paneReason
// as they are added.
type identityActionResult struct {
	Outcome       string          `json:"outcome"`
	IdentityID    core.IdentityID `json:"identityId"`
	Name          *core.Name      `json:"name,omitempty"`
	TerminalsLeft []string        `json:"terminalsLeft,omitempty"`
	Pane          string          `json:"pane,omitempty"`
	PaneReason    string          `json:"paneReason,omitempty"`
	StillListed   []string        `json:"stillListed,omitempty"`
	// Agent may still run after a remove that did not prove its end.
	Agent *api.IdentityAgent `json:"agent,omitempty"`
}
