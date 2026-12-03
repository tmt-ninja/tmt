//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/api"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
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
		result := map[string]any{"outcome": "not-found", "identityId": action.ID}
		if identity == nil {
			return result, nil
		}
		result["name"] = identity.Name
		if string(identity.Name) != action.ExpectedName {
			result["outcome"] = "conflict"
			return result, nil
		}
		binder := newBindingCLI(store, nil)
		if action.Stop {
			app.store = store
			return app.stopIdentityAPI(ctx, root, binder, action, *identity, binding, resume, result)
		}
		return removeIdentityAPI(ctx, root, binder, *identity, binding, result)
	}
}

func identityActionUnavailable(signalled *bool) *api.Fault {
	return &api.Fault{Code: "API_UNAVAILABLE", Signalled: signalled,
		Message: "Operation could not be confirmed. For a write, inspect its operation receipt or current revision before retrying."}
}

func (app application) stopIdentityAPI(ctx context.Context, root home.Root, binder bindingCLI, action api.IdentityAction,
	identity core.Identity, binding *core.Binding, resume *core.ResumeSnapshot, result map[string]any,
) (any, *api.Fault) {
	if binding == nil {
		result["outcome"] = "not-running"
		return result, nil
	}
	noSignal := false
	fault := func(code, message string) (any, *api.Fault) {
		return nil, &api.Fault{Code: code, Message: message, Signalled: &noSignal}
	}
	if resume == nil || resume.Selected == nil {
		return fault("RESUME_UNAVAILABLE", "The member has no recorded agent session, so its process cannot be proven; no agent was stopped.")
	}
	saved := resume.Selected
	if !saved.Driver.HasNativeResumeRuntime() {
		return fault("RESUME_UNSUPPORTED", fmt.Sprintf("The %s driver is not registered; no agent was stopped.", saved.Driver))
	}
	probe := func(ctx context.Context) core.BindingEvidence {
		return lifecycleBindingEvidence(ctx, root, binder, identity, *binding)
	}
	probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	state := probe(probeCtx)
	cancel()
	if state != core.BindingActive && state != core.BindingEndpointLost {
		return fault("RUNTIME_CONFLICT", "The old binding's ownership could not be verified.")
	}
	if binding.Session.Runtime == nil || binding.Session.ProviderSessionID == nil || *binding.Session.ProviderSessionID != saved.ProviderSession {
		return fault("RESUME_UNAVAILABLE", "The old binding has no exact recorded agent session.")
	}
	fence := stopAPIFence{resume: *resume, evidence: probe, root: root}
	switch report := app.stopWithAuxiliaryCleanup(ctx, root, action.Close, identity, binding, &fence).(type) {
	case stopReport:
		reportStopAPI(result, report)
		return result, nil
	case *output.Failure:
		if report.Code == "IDENTITY_ERROR" {
			return nil, identityActionUnavailable(&fence.signalled)
		}
		return nil, &api.Fault{Code: report.Code, Message: report.Message, Signalled: &fence.signalled}
	default:
		return nil, identityActionUnavailable(&fence.signalled)
	}
}

func reportStopAPI(result map[string]any, report stopReport) {
	result["outcome"] = strings.ReplaceAll(report.Outcome, "_", "-")
	if report.Pane != "" && report.Pane != "none" {
		result["pane"] = report.Pane
	}
	if report.PaneReason != "" {
		result["paneReason"] = report.PaneReason
	}
	if len(report.TerminalsLeft) != 0 {
		result["terminalsLeft"] = report.TerminalsLeft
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
		probe, _ = host.ProbeExternalBinding(ctx, root, process.Runner{}, binding)
	}
	evidence, _ := core.EvaluateBinding(identity, &binding, probe)
	return evidence
}

func removeIdentityAPI(ctx context.Context, root home.Root, binder bindingCLI, identity core.Identity,
	binding *core.Binding, result map[string]any,
) (any, *api.Fault) {
	cleanupCtx := ctx
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	active := false
	if binding != nil {
		evidence := lifecycleBindingEvidence(ctx, root, binder, identity, *binding)
		active = evidence == core.BindingActive
		switch {
		case evidence == core.BindingUnknown: // native agent_ended
			return nil, &api.Fault{Code: "AGENT_RUNNING", Message: fmt.Sprintf(
				"%s's host could not be observed, so TMT cannot tell whether its agent ended. Nothing was removed; retry once the host is reachable.", identity.Name)}
		case binding.Session.Runtime != nil:
			recorded := *binding.Session.Runtime
			match := runtime.Unknown
			if recorded.PID <= math.MaxInt32 {
				pid := int(recorded.PID)
				if observed, err := binder.process(ctx, pid); err == nil {
					match = observed.Match(runtime.Incarnation{PID: pid, Start: recorded.StartIdentity})
				}
			}
			if match == runtime.Alive {
				return nil, &api.Fault{Code: "AGENT_RUNNING", Message: fmt.Sprintf(
					"%s's agent is still running; stop it first with tmt stop %s or quit it in its pane, then remove. Nothing was removed.", identity.Name, identity.Name)}
			}
			if match != runtime.Gone {
				return nil, &api.Fault{Code: "AGENT_RUNNING", Message: fmt.Sprintf(
					"%s's agent is suspended or could not be observed, so it cannot be proven ended; exit it in its pane, then remove. Nothing was removed.", identity.Name)}
			}
		}
	}
	// Native remove_by_id clears an active marker through the binding's own
	// host: the shared writer does tmux and a built-in member's supervisor;
	// an external host's driver clears right after, as before.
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
	// host::close_removed_member for any removed binding (advisory).
	if left := pty.CloseOwnedAuxiliaries(cleanupCtx, root, identity.ID); len(left) != 0 {
		result["terminalsLeft"] = left
	}
	if binding != nil && binding.Server.Host == "pty" {
		_ = pty.CloseRemovedMember(cleanupCtx, root, *binding)
	}
	result["outcome"] = "removed"
	return result, nil
}
