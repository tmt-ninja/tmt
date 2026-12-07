package cli

import (
	"context"
	"errors"
	"io"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/pi"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

var errHookLearningUnsaved = errors.New("session-learning diagnostic could not be saved")

// recordHookLearningFailure is native execute's learning.fail for a failed
// callback with a launch scope: budget_timeout once the work deadline
// passed, else worker_error. A turn end defers its diagnostics to the Stop
// capture (native Learning deferred), so it records nothing. Native fails
// when the launch owner cannot be proved live (owner_with) or storage
// cannot be opened or written; only the owner's existing row changes.
func recordHookLearningFailure(ctx context.Context, root home.Root, provider string, launch hookCoordinates, body []byte, spent bool) error {
	driver, binding, known := hookLearningRole(provider, body)
	if !known || hookTurnEnd(provider, body) {
		return nil
	}
	if !proveHookLearningOwner(ctx, launch.Owner) {
		return errHookLearningUnsaved
	}
	reason := "worker_error"
	if spent {
		reason = "budget_timeout"
	}
	// Native Learning::fail tries once within the remaining budget.
	writer, err := storage.OpenExistingCapture(ctx, root, 0)
	if err != nil {
		return errHookLearningUnsaved
	}
	if writer == nil {
		return nil
	}
	defer writer.Close()
	if _, err := writer.RecordHookFailure(ctx, core.HookCaptureLaunch{
		IdentityID: launch.IdentityID, BindingID: launch.BindingID, OwnerPID: launch.Owner.PID, OwnerStart: launch.Owner.StartIdentity,
	}, driver, reason, binding); err != nil {
		return errHookLearningUnsaved
	}
	return nil
}

// hookLearningRole is the provider's learning driver and native hook_role
// (provider_hook_command.rs:229-249): a lifecycle event that no observer
// decoder (prompt, turn, activity) claims binds the launch.
func hookLearningRole(provider string, body []byte) (core.DriverName, bool, bool) {
	switch provider {
	case "agy":
		return core.DriverAgy, agyBindingRole(body), true
	case "claude":
		_, lifecycle := claude.DecodeLifecycle(body)
		_, stop := claude.DecodeStop(body)
		return core.DriverClaude, lifecycle && !stop && claude.PromptSession(body) == "", true
	case "codex":
		_, lifecycle := codex.DecodeLifecycleHook(body)
		_, activity := codex.DecodeActivityHook(body)
		return core.DriverCodex, lifecycle && !activity, true
	case "pi":
		hook, decoded := pi.DecodeHook(body)
		return core.DriverName("pi"), decoded && (hook.Kind == pi.HookSessionStart || hook.Kind == pi.HookSessionShutdown), true
	}
	return "", false, false
}

// hookLearningUnsaved is a failed callback's output after its diagnostic
// could not be saved: native writes the line to stderr before the
// callback's own diagnostic and stdout.
type hookLearningUnsaved struct{ output.Report }

func (r hookLearningUnsaved) HumanDiagnosticFirst(w io.Writer) error {
	if _, err := io.WriteString(w, flavor.Binary+": session-learning diagnostic could not be saved.\n"); err != nil {
		return err
	}
	if diagnostic, ok := r.Report.(interface{ HumanDiagnostic(io.Writer) error }); ok {
		return diagnostic.HumanDiagnostic(w)
	}
	return nil
}

// HumanDiagnosticFirst keeps native execute's order for a failed callback:
// its context warning on stderr before the provider-facing stdout.
func (r hookBudgetReport) HumanDiagnosticFirst(w io.Writer) error { return r.HumanDiagnostic(w) }

// HumanDiagnosticFirst writes the Pi callback's stderr before its stdout.
func (report piHookReport) HumanDiagnosticFirst(w io.Writer) error { return report.HumanDiagnostic(w) }
