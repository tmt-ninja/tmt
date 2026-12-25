package cli

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// foregroundLaunchAdmission is native run_command/run.rs can_admit
// (:548-605) for every foreground launch, observed once within 3 s on the
// bound row's recorded process:
//   - a live or stopped recorded agent refuses (5);
//   - a resume then refuses anything not proved gone (check_process,
//     run_command/resume.rs:66-89);
//   - an unconfirmed process fences the exact row (running becomes unknown)
//     and warns that automatic delivery is off; a driver launch's exact-row
//     intent then refuses the changed row, a plain one launches without
//     foreground admission (canAdmit false);
//   - a gone process launches with its row as stored.
//
// Storage launch writers keep only their exact-row fences.
func foregroundLaunchAdmission(ctx context.Context, store ports.Store, entry *bindingEntry, resume bool,
	stderr io.Writer,
) (canAdmit bool, failure *output.Failure) {
	return foregroundLaunchAdmissionWith(ctx, (runtime.Observer{Process: process.Runner{}}).Observe, store, entry, resume, stderr)
}

func foregroundLaunchAdmissionWith(ctx context.Context, observe func(context.Context, int) (runtime.Observation, error),
	store ports.Store, entry *bindingEntry, resume bool, stderr io.Writer,
) (bool, *output.Failure) {
	binding := *entry.binding
	recorded := binding.Session.Runtime
	if recorded == nil {
		return true, nil
	}
	expected := runtime.Incarnation{PID: int(recorded.PID), Start: recorded.StartIdentity}
	var observed runtime.Observation
	if recorded.PID > 0 && recorded.PID <= math.MaxInt32 {
		probe, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		observed, _ = observe(probe, expected.PID)
		cancel()
	}
	if (observed.State == runtime.Alive || observed.State == runtime.Suspended) && observed.Incarnation.Same(expected) {
		if program := binding.Session.PlainProgram; observed.State == runtime.Alive && program != nil && core.ShellCommand(*program) {
			failure := bindingFailure("RUNTIME_CONFLICT", fmt.Sprintf("This shell runs as the program of %s. Nothing was started.", entry.identity.Name), 5)
			failure.Suggestion = "Type exit to end this shell, then run the same command again, in another terminal if this one closes."
			return false, failure
		}
		return false, bindingFailure("RUNTIME_CONFLICT",
			"An agent is still attached to this pane (possibly suspended). Resume it with fg or exit it first.", 5)
	}
	gone := observed.Match(expected) == runtime.Gone
	if resume && !gone {
		snapshot := core.ResumeSnapshot{Identity: *entry.identity, PriorBinding: &binding}
		// preflightResume renders check_process's message for this observation.
		return false, preflightResume(ctx, func(context.Context, int) (runtime.Observation, error) { return observed, nil }, snapshot)
	}
	if gone {
		return true, nil
	}
	var fenced *core.Binding
	err := store.Write(ctx, func(tx ports.StoreTx) error {
		var err error
		fenced, err = tx.Bindings().FenceUnconfirmedRuntime(binding)
		return err
	})
	if err != nil || fenced == nil {
		return false, bindingFailure("RUNTIME_CONFLICT", "The runtime attachment changed before launch; no command was launched.", 5)
	}
	// The launch keeps the row it observed, as native does: its exact-row
	// launch intent then refuses the fenced row (run.rs:745-760).
	file, _ := stderr.(*os.File)
	_ = clistyle.WriteWarning(stderr, clistyle.DiagnosticTerminal(file, nil), flavor.Binary+
		": automatic delivery is off for this run: TMT can't confirm who owns this pane; retry after this command exits",
		flavor.Binary+" run "+core.CommandWord(string(entry.identity.Name)))
	return false, nil
}
