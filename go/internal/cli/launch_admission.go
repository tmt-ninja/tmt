package cli

import (
	"context"
	"math"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

// resumeLaunchAdmission is native run_command/run.rs can_admit (:548-566)
// for a resume launch: the bound row's recorded process is observed once,
// within 3 s. A live or stopped recorded agent refuses; for a resume,
// check_process (run_command/resume.rs:66-89) then refuses anything but a
// proved-gone process. A gone process proceeds with its row as stored:
// storage BeginResumeLaunch keeps only the exact-row fence.
func resumeLaunchAdmission(ctx context.Context, identity core.Identity, binding core.Binding) *output.Failure {
	return resumeLaunchAdmissionWith(ctx, (runtime.Observer{Process: process.Runner{}}).Observe, identity, binding)
}

func resumeLaunchAdmissionWith(ctx context.Context, observe func(context.Context, int) (runtime.Observation, error),
	identity core.Identity, binding core.Binding,
) *output.Failure {
	recorded := binding.Session.Runtime
	if recorded == nil {
		return nil
	}
	expected := runtime.Incarnation{PID: int(recorded.PID), Start: recorded.StartIdentity}
	var observed runtime.Observation
	if recorded.PID > 0 && recorded.PID <= math.MaxInt32 {
		probe, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		observed, _ = observe(probe, expected.PID)
		cancel()
	}
	if (observed.State == runtime.Alive || observed.State == runtime.Suspended) && observed.Incarnation == expected {
		return bindingFailure("RUNTIME_CONFLICT",
			"An agent is still attached to this pane (possibly suspended). Resume it with fg or exit it first.", 5)
	}
	if observed.Match(expected) == runtime.Gone {
		return nil
	}
	snapshot := core.ResumeSnapshot{Identity: identity, PriorBinding: &binding}
	// preflightResume is check_process's message for the unconfirmed case.
	return preflightResume(ctx, func(context.Context, int) (runtime.Observation, error) { return observed, nil }, snapshot)
}
