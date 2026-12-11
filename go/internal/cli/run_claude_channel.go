//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// preflightClaudeLaunch resolves the executable once for the version check
// and foreground launch. An untested supported build carries an advisory.
func preflightClaudeLaunch(ctx context.Context, root home.Root, command ports.ProcessSpec) (ports.ProcessSpec, string, *output.Failure) {
	unavailable := func(message string) (ports.ProcessSpec, string, *output.Failure) {
		return ports.ProcessSpec{}, "", bindingFailure("CHANNEL_UNAVAILABLE", message, 1)
	}
	if command.Path == "" {
		return unavailable("The provider version could not be verified.")
	}
	executable, err := filepath.Abs(command.Path)
	if err != nil {
		return unavailable("The provider version could not be verified.")
	}
	command.Path = executable
	note, err := channel.PreflightClaude(ctx, process.Runner{}, root, command)
	switch {
	case err == nil:
		return command, note, nil
	case errors.Is(err, channel.ErrPathTooLong):
		// Native claude/channel.rs check_provider ChannelError::PathTooLong.
		return unavailable("The channel socket path is too long for a Unix socket.")
	case errors.Is(err, channel.ErrProviderVersion):
		return ports.ProcessSpec{}, "", bindingFailure("CHANNEL_PROVIDER_UNSUPPORTED", "The selected Claude Code version is outside the supported channel range.", 1)
	case errors.Is(err, channel.ErrProviderUnavailable):
		return unavailable("The provider version could not be verified.")
	default:
		return unavailable("Could not prepare the Claude message channel. No agent was launched.")
	}
}

// enrollClaudeLaunch hands the prepared hook command and exact launch intent
// to the adapter. The lease never supplies a provider session.
func enrollClaudeLaunch(ctx context.Context, runner ports.Process, root home.Root, entry bindingEntry,
	probe core.EndpointProbe, intent *hookLaunchIntent, preparedCommand ports.ProcessSpec,
) (*channel.ClaudeLease, error) {
	if entry.identity == nil || entry.binding == nil || intent == nil ||
		intent.Driver != core.DriverClaude || intent.Expected.IdentityID != entry.identity.ID ||
		!reflect.DeepEqual(intent.Expected, *entry.binding) {
		return nil, channel.ErrEnrollment
	}
	// Native run.rs run_bound: the channel server calls core_executable::selected.
	executable, err := invoke.CoreExecutable()
	if err != nil {
		return nil, err
	}
	return channel.EnrollClaude(ctx, runner, channel.ClaudeEnrollment{
		Root: root, Identity: *entry.identity, Binding: *entry.binding, Probe: probe,
		LaunchOwner: intent.Owner, Command: preparedCommand, TMTExecutable: executable,
	})
}

// claudeEnrollmentFailure is native run_command/channel.rs enrollment_failure
// (:149-157) for a Claude lease: CHANNEL_UNAVAILABLE with the ChannelError's
// own text (runtime/channel.rs Display :359-393). Every other failure of the
// lease is native's Enrollment, "could not be recorded".
func claudeEnrollmentFailure(err error) *output.Failure {
	message := "The channel enrollment could not be recorded."
	switch {
	case errors.Is(err, channel.ErrOccupied):
		message = "An earlier channel enrollment of this binding may still be in use or cannot be verified."
	case errors.Is(err, channel.ErrPathTooLong):
		message = "The channel socket path is too long for a Unix socket."
	case errors.Is(err, channel.ErrUnattributed):
		message = "The pane this launch runs in cannot be identified, so its channel enrollment could not be recorded."
	}
	return bindingFailure("CHANNEL_UNAVAILABLE", message, 1)
}

func (app application) serveClaudeChannel(ctx context.Context, root home.Root, operands []string, stdout io.Writer) int {
	out, ok := stdout.(*os.File)
	if !ok || app.stdin == nil {
		return 1
	}
	request, err := channel.ParseClaudeServeRequest(root, operands, Version)
	if err != nil || channel.ServeClaude(ctx, request, process.Runner{}, app.stdin, out) != nil {
		return 1
	}
	return 0
}
