//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/pi"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// preflightPiLaunch is native run_command/channel.rs prepare with PiChannel
// preflight: only an interactive launch without a startup prompt, a socket
// path that fits and exactly the supported Pi version may enroll.
func preflightPiLaunch(ctx context.Context, root home.Root, command ports.ProcessSpec) (ports.ProcessSpec, *output.Failure) {
	if !pi.StartsAtPrompt(command) {
		return ports.ProcessSpec{}, piChannelFailure(errPiStartupPrompt)
	}
	if command.Path == "" {
		return ports.ProcessSpec{}, piChannelFailure(channel.ErrProviderUnavailable)
	}
	executable, err := filepath.Abs(command.Path)
	if err != nil {
		return ports.ProcessSpec{}, piChannelFailure(channel.ErrProviderUnavailable)
	}
	command.Path = executable
	if err := channel.PreflightPi(ctx, process.Runner{}, root, command); err != nil {
		return ports.ProcessSpec{}, piChannelFailure(err)
	}
	return command, nil
}

var errPiStartupPrompt = errors.New("PiChannel requires an interactive launch without a startup prompt")

// piChannelFailure is native enrollment_failure with ChannelError's text.
func piChannelFailure(err error) *output.Failure {
	var version *channel.PiVersionError
	switch {
	case errors.Is(err, errPiStartupPrompt):
		return bindingFailure("CHANNEL_UNAVAILABLE", "This command line cannot be launched with a channel: "+errPiStartupPrompt.Error(), 1)
	case errors.As(err, &version):
		return bindingFailure("CHANNEL_PROVIDER_UNSUPPORTED",
			fmt.Sprintf("The provider version %q is outside the supported channel range.", version.Found), 1)
	case errors.Is(err, channel.ErrProviderUnavailable):
		return bindingFailure("CHANNEL_UNAVAILABLE", "The provider version could not be verified.", 1)
	case errors.Is(err, channel.ErrPathTooLong):
		return bindingFailure("CHANNEL_UNAVAILABLE", "The channel socket path is too long for a Unix socket.", 1)
	case errors.Is(err, channel.ErrOccupied):
		return bindingFailure("CHANNEL_UNAVAILABLE",
			"An earlier channel enrollment of this binding may still be in use or cannot be verified.", 1)
	case errors.Is(err, channel.ErrUnattributed):
		return bindingFailure("CHANNEL_UNAVAILABLE",
			"The pane this launch runs in cannot be identified, so its channel enrollment could not be recorded.", 1)
	default:
		return bindingFailure("CHANNEL_UNAVAILABLE", "The channel enrollment could not be recorded.", 1)
	}
}

// enrollPiLaunch hands the verified binding, launch owner and resume session
// to the adapter, as native run.rs does before the foreground spawns.
func enrollPiLaunch(ctx context.Context, runner ports.Process, root home.Root, entry bindingEntry,
	probe core.EndpointProbe, intent *hookLaunchIntent, preparedCommand ports.ProcessSpec,
) (*channel.PiLease, error) {
	if entry.identity == nil || entry.binding == nil || intent == nil ||
		intent.Driver != "pi" || intent.Expected.IdentityID != entry.identity.ID ||
		!reflect.DeepEqual(intent.Expected, *entry.binding) {
		return nil, channel.ErrEnrollment
	}
	resume := ""
	if intent.Resume != nil {
		resume = intent.Resume.ProviderSession
	}
	return channel.EnrollPi(ctx, runner, channel.PiEnrollment{
		Root: root, Identity: *entry.identity, Binding: *entry.binding, Probe: probe,
		LaunchOwner: intent.Owner, Command: preparedCommand, ResumeSession: resume,
	})
}
