//go:build darwin || linux

package cli

import (
	"context"
	"io"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// preparePiResume is native drivers/pi.rs PiRuntime::resume followed by
// PiLifecycle::resume_settings: `--session <id>`, then the resolved model and
// thinking effort, each replacing an earlier flag. Storage already omits a
// placeholder state model (native concrete_model).
func preparePiResume(ctx context.Context, root home.Root, inv invocation, snapshot *core.ResumeSnapshot,
	selected core.ResumePlan, executable, dir string, stderr io.Writer, options *startOptionsPlan,
) (runPlan, *output.Failure) {
	session := snapshot.Selected
	// Native first_party_resume: first-party Pi sessions are UUIDs.
	if !drivers.ExactSession(session.ProviderSession) {
		return runPlan{}, bindingFailure("RUNTIME_ERROR", "Could not prepare runtime resume.", 1)
	}
	model, effort := resumeSettings(inv, snapshot, "pi")
	args := []string{"--session", session.ProviderSession}
	for _, setting := range []struct{ flag, value string }{{"--model", model}, {"--thinking", effort}} {
		if setting.value == "" {
			continue
		}
		if index := slices.Index(args, setting.flag); index >= 0 {
			args = slices.Delete(args, index, min(index+2, len(args)))
		}
		args = append(args, setting.flag, setting.value)
	}
	args, ok := options.give(dir, args)
	if !ok {
		return runPlan{}, startOptionsUnavailable()
	}
	launch := ports.AgentLaunch{
		Identity: snapshot.Identity.ID, Name: snapshot.Identity.Name, Dir: dir, HomeDir: root.Dir,
	}
	command, err := drivers.Command("pi", executable, launch, args)
	if err != nil {
		return runPlan{}, bindingFailure("RUNTIME_ERROR", "Could not prepare runtime resume.", 1)
	}
	plan := runPlan{
		binding: bindingSelection{id: snapshot.Identity.ID, resume: snapshot, resumePlan: selected}, provider: "pi",
		resume: &core.ResumeExpectation{
			IdentityID: snapshot.Identity.ID, Driver: session.Driver, ProviderSession: session.ProviderSession,
			Fence: snapshot.Fence, ResumePlan: selected,
		},
		command: command, options: options,
	}
	if preset := snapshot.ReplayPreset; preset != nil {
		plan.command.Env = resumeEnvironment(plan.command.Env, preset.Env)
	}
	warnUnassociatedResume(stderr, snapshot)
	required := selected.Channel != nil && *selected.Channel
	// Native remember_channel: a flagless resume never writes the choice.
	plan.channelChoice = resumeChannelChoice(inv, required)
	if required {
		channelCommand, failure := preflightPiLaunch(ctx, root, plan.command)
		if failure != nil {
			return runPlan{}, resumeChannelFailure(inv, snapshot.Identity.Name, failure)
		}
		plan.command, plan.piChannel = channelCommand, true
	}
	return plan, nil
}
