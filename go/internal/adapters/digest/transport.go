package digest

import (
	"context"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// TmuxLaunchGuard supplies the ordinary guarded transport for a verified foreground
// launch. The installed channel can prevent pane input at the last boundary.
func TmuxLaunchGuard(root home.Root, client tmux.Client, readLaunch func(context.Context, core.IdentityID) (*core.DigestLaunchFence, error), delay time.Duration) LaunchGuard {
	return LaunchGuard{
		ReadLaunch: readLaunch,
		Host:       client,
		Runtime:    runtime.Observer{Process: client.Process},
		Send:       guardedDigestSend(root, client, client.Process, delay),
	}
}

func guardedDigestSend(root home.Root, host delivery.PasteHost, runner ports.Process, delay time.Duration) func(context.Context, core.DigestLaunchFence, string) (ports.DeliveryOutcome, bool, error) {
	return func(ctx context.Context, launch core.DigestLaunchFence, text string) (ports.DeliveryOutcome, bool, error) {
		b := launch.Expected
		target := delivery.PasteTarget{
			Pane:     ports.PaneRef{Server: b.Server.Socket, PaneID: b.PaneID},
			Binding:  &b,
			Identity: core.Identity{ID: b.IdentityID},
		}
		input := ports.DeliveryInput{Text: text, Submit: drivers.Enter(), BeforeSubmit: delay}
		if launch.Driver == core.DriverAgy {
			// Native host::driver::send verifies runtime status again after
			// the capture writer, before it submits the prompt.
			if _, err := delivery.CheckPasteTarget(ctx, host, runner, root, target); err != nil {
				return ports.DeliveryNotStarted, false, err
			}
			live, err := agyDigestRuntimeLive(ctx, runtime.Observer{Process: runner}, b.Session)
			if err != nil || !live {
				return ports.DeliveryNotStarted, false, err
			}
			outcome, err := host.Deliver(ctx, target.Pane, input)
			return outcome, false, err
		}
		outcome, _, err := delivery.GuardedPaste(ctx, host, runner, root, target, input)
		// A successful pane submit alone does not confirm a provider turn.
		return outcome, false, err
	}
}
