package digest

import (
	"context"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/delivery"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
	"github.com/tmt-ninja/tmt/go/internal/adapters/host"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pty"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// TmuxLaunchGuard supplies the ordinary guarded transport for a verified foreground
// launch. The installed channel can prevent pane input at the last boundary.
func TmuxLaunchGuard(root home.Root, client tmux.Client, readLaunch func(context.Context, core.IdentityID) (*core.DigestLaunchFence, error), delay time.Duration) LaunchGuard {
	send := guardedDigestSend(root, client, client.Process, delay)
	return LaunchGuard{
		ReadLaunch: readLaunch,
		prove:      tmuxIdleProof(client.ProbeBinding, (runtime.Observer{Process: client.Process}).ProveBoundMain),
		send: func(ctx context.Context, launch core.DigestLaunchFence, text string, _ idleRecheck) (ports.DeliveryOutcome, bool, error) {
			return send(ctx, launch, text)
		},
	}
}

func tmuxIdleProof(probeBinding func(context.Context, ports.PaneRef) (core.EndpointProbe, error),
	proveMain func(context.Context, core.Identity, core.Binding, core.EndpointProbe) (runtime.BoundProvider, error),
) idleProof {
	return func(ctx context.Context, launch core.DigestLaunchFence) (bool, error) {
		binding := launch.Expected
		if binding.Server.Host != "tmux" {
			return false, nil
		}
		probe, err := probeBinding(ctx, ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID})
		if err != nil {
			return false, err
		}
		provider, err := proveMain(ctx, core.Identity{ID: binding.IdentityID}, binding, probe)
		key := binding.Session.Runtime
		return provider.Name == string(launch.Driver) && uint64(provider.Incarnation.PID) == key.PID &&
			provider.Incarnation.Start == key.StartIdentity, err
	}
}

// NonTmuxLaunchGuard verifies the host's saved pane and live process starts
// before the claim and again before the named check sends its checklist.
func NonTmuxLaunchGuard(root home.Root, readLaunch func(context.Context, core.IdentityID) (*core.DigestLaunchFence, error), delay time.Duration) LaunchGuard {
	runner := process.Runner{}
	probe := func(ctx context.Context, binding core.Binding) (core.EndpointProbe, error) {
		if binding.Server.Host == "pty" {
			return pty.SnapshotMember(ctx, root, binding)
		}
		return host.ProbeExternalBinding(ctx, root, runner, binding)
	}
	return LaunchGuard{
		ReadLaunch: readLaunch,
		prove:      nonTmuxIdleProof(probe, (runtime.Observer{Process: runner}).Observe),
		send: func(ctx context.Context, launch core.DigestLaunchFence, text string, recheck idleRecheck) (ports.DeliveryOutcome, bool, error) {
			binding := launch.Expected
			identity := core.Identity{ID: binding.IdentityID}
			if binding.Server.Host == "pty" {
				outcome, err := pty.DeliverMember(ctx, root, identity, binding, text, delay)
				return outcome, false, err
			}
			// SendExternal calls ready before the prompt and again only when
			// the prompt definitely sent nothing. LaunchGuard checked the first.
			first := true
			var recheckErr error
			outcome, err := host.SendExternal(ctx, root, runner, identity, binding, text, delay, func(ctx context.Context) bool {
				if first {
					first = false
					return true
				}
				var ready bool
				ready, recheckErr = recheck(ctx)
				return ready && recheckErr == nil
			})
			if recheckErr != nil {
				err = recheckErr
			}
			return outcome, false, err
		},
	}
}

// Native host/driver.rs::status verifies the endpoint before binding_runtime.
// A failed host or process observation cannot establish readiness.
func nonTmuxIdleProof(probeBinding func(context.Context, core.Binding) (core.EndpointProbe, error),
	observe func(context.Context, int) (runtime.Observation, error),
) idleProof {
	return func(ctx context.Context, launch core.DigestLaunchFence) (bool, error) {
		binding := launch.Expected
		if binding.Server.Host == "" || binding.Server.Host == "tmux" {
			return false, nil
		}
		probe, err := probeBinding(ctx, binding)
		if err != nil {
			return false, nil
		}
		state, _ := core.EvaluateBinding(core.Identity{ID: binding.IdentityID}, &binding, probe)
		if state != core.BindingActive {
			return false, nil
		}
		for _, key := range []*core.ProcessIncarnation{binding.Session.Runtime, binding.Session.LaunchOwner} {
			if key.PID > 1<<31-1 {
				return false, nil
			}
			expected := runtime.Incarnation{PID: int(key.PID), Start: key.StartIdentity}
			actual, err := observe(ctx, expected.PID)
			if err != nil || actual.Match(expected) != runtime.Alive {
				return false, nil
			}
		}
		return true, nil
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
		outcome, _, err := delivery.GuardedPaste(ctx, host, runner, root, target, input)
		// A successful pane submit alone does not confirm a provider turn.
		return outcome, false, err
	}
}
