package cli

import (
	"context"
	"encoding/json"
	"io"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// bindCompletion is native binding_command/session.rs Completion: whether
// the bound pane's provider session is known, and why a verifiable one was
// not recorded.
type bindCompletion struct {
	unbound *bool
	warning *bindCompletionWarning
}

type bindCompletionWarning struct {
	reason, fix string
}

// completeBinding is native session::complete after an explicit bind: the
// bind's own caller-session admission, then a reread of the same binding.
func (app application) completeBinding(ctx context.Context, root home.Root, binding core.Binding) bindCompletion {
	attempted := app.completeCallerBinding(ctx, root, binding)
	var completion bindCompletion
	current := app.readBoundResume(ctx, root, binding)
	if current == nil {
		return completion
	}
	state := current.PriorBinding.Session
	completion.unbound = sessionUnbound(state, current.Selected)
	deadline := time.Now().Add(callerSessionBudget)
	readCtx, cancel := context.WithDeadline(context.WithoutCancel(ctx), deadline)
	defer cancel()
	observer := runtime.Observer{Process: process.Runner{}}
	type observed struct {
		driver  core.DriverName
		process core.ProcessIncarnation
	}
	drivers := make([]core.DriverName, 0, len(callerSessionHarnesses))
	for _, harness := range callerSessionHarnesses {
		drivers = append(drivers, harness.name)
	}
	replacements, _ := observer.ObserveReplacements(readCtx, current.PriorBinding.PanePID, drivers)
	var processes []observed
	for _, harness := range callerSessionHarnesses {
		if replacement := replacements[harness.name]; replacement.PID != 0 {
			processes = append(processes, observed{harness.name, replacement})
		}
	}
	if completion.unbound != nil && !*completion.unbound && len(processes) == 1 && state.Runtime != nil &&
		*state.Runtime == processes[0].process && current.Selected != nil && current.Selected.Driver == processes[0].driver {
		return completion
	}
	if state.StartRefusal == nil && len(processes) == 0 && attempted != "budget" && attempted != "storage" && attempted != "stale-commit" {
		return completion
	}
	reason := unrecordedReason(attempted)
	if state.StartRefusal != nil {
		// The stored refusal is native StartRefusal's JSON document.
		var recorded struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal([]byte(*state.StartRefusal), &recorded)
		reason = startRefusalExplanation(recorded.Reason)
	}
	warning := bindCompletionWarning{reason: "The pane is bound, but the provider session was not recorded: " + reason,
		fix: "In that pane, send the agent a new prompt after installing provider hooks with: " + flavor.Binary + " setup"}
	if current.Selected != nil {
		warning.fix = "Exit the agent in that pane, then run: " + flavor.Binary + " resume -- " +
			core.CommandWord(string(current.Identity.Name))
	}
	completion.warning = &warning
	return completion
}

func (app application) readBoundResume(ctx context.Context, root home.Root, binding core.Binding) *core.ResumeSnapshot {
	store := app.store
	if store == nil {
		// Native complete rereads with Storage::context_by_identity
		// (binding_command/session.rs:28-45), a plain read under no caller
		// budget. OpenExistingCapture bounds only SQLite busy wait without
		// creating or migrating storage or aborting a slow read at 500 ms.
		readCtx := context.WithoutCancel(ctx)
		opened, err := storage.OpenExistingCapture(readCtx, root, callerSessionBudget)
		if err != nil || opened == nil {
			return nil
		}
		defer opened.Close()
		store = opened
		ctx = readCtx
	}
	var snapshot *core.ResumeSnapshot
	_ = store.Read(ctx, func(tx ports.StoreTx) error {
		current, err := tx.Bindings().ReadResume(binding.IdentityID)
		if err == nil && current != nil && current.PriorBinding != nil && current.PriorBinding.ID == binding.ID {
			snapshot = current
		}
		return err
	})
	return snapshot
}

// sessionUnbound is native BindingSessionState::unbound
// (binding/session/start.rs:70-81).
func sessionUnbound(state core.BindingSessionState, remembered *core.ResumeSession) *bool {
	if state.StartRefusal != nil {
		return new(true)
	}
	if state.RuntimeState == "running" && state.Runtime != nil && state.ProviderSessionID != nil &&
		remembered != nil && remembered.ProviderSession == *state.ProviderSessionID {
		return new(false)
	}
	return nil
}

// unrecordedReason is native session.rs unrecorded_reason.
func unrecordedReason(attempted string) string {
	switch {
	case strings.HasPrefix(attempted, "environment ("):
		return attempted
	case attempted == "budget":
		return "the bounded session-verification allowance was exhausted"
	case attempted == "binding":
		return "the verified caller is not this target binding"
	case attempted == "storage" || attempted == "stale-commit":
		return "the verified session could not be committed"
	}
	return "TMT could not verify the provider's session ID in this pane"
}

// startRefusalExplanation is native StartRefusalReason::explanation.
func startRefusalExplanation(reason string) string {
	switch reason {
	case "driver_mismatch":
		return "the provider differs from the recorded driver"
	case "previous_session_live":
		return "the recorded session is still running"
	case "previous_session_unknown":
		return "the old process could not be conclusively verified"
	case "private_process_unverified":
		return "a private main provider process could not be verified"
	case "shared_runtime":
		return "a shared runtime cannot be adopted from pane evidence"
	case "pane_process":
		return "the provider is the pane process itself"
	case "admission_refused":
		return "the session admission was refused"
	}
	return "the provider start was not learned for this launch"
}

func (c bindCompletion) document() bindingCallerSession {
	var unbound any
	if c.unbound != nil {
		unbound = *c.unbound
	}
	return bindingCallerSession{Unbound: unbound}
}

// sessionWarningJSON keeps native's member order (binding_command.rs:968).
type sessionWarningJSON struct {
	Code   string `json:"code"`
	Reason string `json:"reason"`
	Fix    string `json:"fix"`
}

func (c bindCompletion) jsonWarning() *sessionWarningJSON {
	if c.warning == nil {
		return nil
	}
	return &sessionWarningJSON{Code: "SESSION_NOT_RECORDED", Reason: c.warning.reason, Fix: c.warning.fix}
}

func (c bindCompletion) writeWarning(stderr io.Writer) {
	if c.warning == nil {
		return
	}
	term := outputTerminal(stderr)
	_ = clistyle.WriteWarning(stderr, term, c.warning.reason, "")
	_ = clistyle.WriteFix(stderr, term, c.warning.fix)
}
