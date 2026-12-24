//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func prepareCodexChannel(ctx context.Context, root home.Root, plan runPlan, driver codex.Driver, launch ports.AgentLaunch) (runPlan, *output.Failure) {
	var err error
	driver.Executable, err = filepath.Abs(driver.Executable)
	if err != nil {
		return runPlan{}, channelLaunchFailure(err)
	}
	plan.command, err = driver.ChannelLaunchCommand(launch)
	if err != nil {
		return runPlan{}, channelLaunchFailure(err)
	}
	if plan.options != nil {
		args, ok := plan.options.give(launch.Dir, plan.command.Args)
		if !ok {
			return runPlan{}, startOptionsUnavailable()
		}
		plan.command.Args = args
	}
	if plan.binding.resume != nil && plan.binding.resume.ReplayPreset != nil {
		plan.command.Env = resumeEnvironment(plan.command.Env, plan.binding.resume.ReplayPreset.Env)
	}
	codexPlan, err := channel.PlanCodexLaunch(plan.command, launch.Dir, launch.Resume)
	if err != nil {
		return runPlan{}, channelLaunchFailure(err)
	}
	qualified, advisory, err := channel.PreflightCodexPlan(ctx, process.Runner{}, root, codexPlan)
	if err != nil {
		return runPlan{}, channelLaunchFailure(err)
	}
	plan.codexChannel, plan.channelNote = &qualified, advisory
	if plan.resume == nil {
		choice := true
		plan.channelChoice = &choice
	}
	return plan, nil
}

func channelLaunchFailure(err error) *output.Failure {
	if errors.Is(err, channel.ErrProviderVersion) || errors.Is(err, channel.ErrProviderUnqualified) {
		return bindingFailure("CHANNEL_PROVIDER_UNSUPPORTED", "The selected Codex build is unsupported for message channels. No agent was launched.", 1)
	}
	if errors.Is(err, channel.ErrCodexLaunchArguments) {
		return bindingFailure("CHANNEL_UNSUPPORTED", "The selected Codex arguments are unsupported for message channels. No agent was launched.", 1)
	}
	return bindingFailure("CHANNEL_UNAVAILABLE", "Could not prepare the Codex message channel. No agent was launched.", 1)
}

// runChannelServerCommand is the hidden channel server's entry, native
// channel_server_command.rs execute: a harness with no registered channel
// is CHANNEL_UNSUPPORTED, and a registered channel whose server stops with
// an error is CHANNEL_SERVER_FAILED, each published with status 1. The
// error itself is the failure's cause, which the human text does not show
// (command-output lib.rs write_human). Pi registers a channel that has no
// stdio server (runtime/channel.rs :585-595), so it is the second.
func (app application) runChannelServerCommand(ctx context.Context, root home.Root, inv invocation, stdout, stderr io.Writer) int {
	status := 1
	switch inv.operands[0] {
	case "claude":
		status = app.serveClaudeChannel(ctx, root, inv.operands, stdout)
	case "codex":
		status = app.runChannelServer(ctx, root, inv, stdout)
	case "pi":
	default:
		return publish(stdout, stderr, bindingFailure("CHANNEL_UNSUPPORTED",
			"No message channel is registered for that agent driver.", 1), inv.json)
	}
	if status != 0 {
		return publish(stdout, stderr, bindingFailure("CHANNEL_SERVER_FAILED", "The message channel server stopped.", 1), inv.json)
	}
	return 0
}

func (app application) runChannelServer(ctx context.Context, root home.Root, inv invocation, stdout io.Writer) int {
	out, ok := stdout.(*os.File)
	if !ok {
		return 1
	}
	request, err := channel.ParseCodexServeRequest(root, inv.operands, Version)
	if err != nil || channel.ServeCodexSupervisor(ctx, request, process.Runner{}, app.stdin, out) != nil {
		return 1
	}
	return 0
}

func enrollCodexLaunch(ctx context.Context, runner ports.Process, root home.Root, entry bindingEntry,
	probe core.EndpointProbe, intent *hookLaunchIntent, plan channel.QualifiedCodexPlan,
) (*channel.CodexLaunchLease, error) {
	// Native run.rs run_bound: the channel server calls core_executable::selected.
	executable, err := invoke.CoreExecutable()
	if err != nil {
		return nil, err
	}
	return channel.EnrollCodex(ctx, runner, channel.CodexEnrollment{
		Root: root, Identity: *entry.identity, Binding: *entry.binding, Probe: probe, LaunchOwner: intent.Owner,
		Plan: plan, TMTExecutable: executable, ClientVersion: Version,
	})
}
