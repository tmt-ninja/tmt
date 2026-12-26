package digest

import (
	"context"
	"reflect"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/channel"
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
	observer := runtime.Observer{Process: client.Process}
	return LaunchGuard{
		ReadLaunch: readLaunch,
		prove:      tmuxIdleProof(client.ProbeBinding, observer.ProveBoundMain, observer),
		send: func(ctx context.Context, launch core.DigestLaunchFence, text string, _ idleRecheck) (ports.DeliveryOutcome, bool, error) {
			return send(ctx, launch, text)
		},
	}
}

// TmuxIdleLaunchGuard uses the enrolled Claude or Codex channel for idle
// checklists, while keeping the claim tied to the exact admitted binding.
func TmuxIdleLaunchGuard(root home.Root, client tmux.Client,
	readLaunch func(context.Context, core.IdentityID) (*core.DigestLaunchFence, error),
	readTarget func(context.Context, core.IdentityID) (*core.ResumeSnapshot, error), delay time.Duration,
) LaunchGuard {
	guard := TmuxLaunchGuard(root, client, readLaunch, delay)
	paste := guard.send
	probe := func(ctx context.Context, binding core.Binding) (core.EndpointProbe, error) {
		return client.ProbeBinding(ctx, ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID})
	}
	guard.send = func(ctx context.Context, launch core.DigestLaunchFence, text string, recheck idleRecheck) (ports.DeliveryOutcome, bool, error) {
		if launch.Driver != core.DriverClaude && launch.Driver != core.DriverCodex {
			return paste(ctx, launch, text, recheck)
		}
		binding := launch.Expected
		enrolled, err := channel.EnrolledDriver(root, binding.ID)
		if err != nil {
			return ports.DeliveryNotStarted, false, err
		}
		if enrolled != launch.Driver {
			return paste(ctx, launch, text, recheck)
		}
		target, err := readTarget(ctx, binding.IdentityID)
		if err != nil || target == nil || target.Identity.ID != binding.IdentityID ||
			!reflect.DeepEqual(target.PriorBinding, &binding) {
			return ports.DeliveryNotStarted, false, err
		}
		result := sendIdleAdvisory(ctx, root, client.Process, probe, target.Identity, binding, enrolled, "", text)
		outcome, started, fallback := idleAdvisoryOutcome(result)
		if !fallback {
			return outcome, started, nil
		}
		if ready, err := recheck(ctx); err != nil || !ready {
			return ports.DeliveryNotStarted, false, err
		}
		return paste(ctx, launch, text, recheck)
	}
	return guard
}

// TmuxCheckLaunchGuard adds native recorded-runtime readiness and ordinary
// channel routing for remembered Pi to named check's idle path.
func TmuxCheckLaunchGuard(root home.Root, client tmux.Client, identity core.Identity,
	readLaunch func(context.Context, core.IdentityID) (*core.DigestLaunchFence, error),
	readTarget func(context.Context) (*core.ResumeSnapshot, error), build string, delay time.Duration,
) LaunchGuard {
	guard := TmuxIdleLaunchGuard(root, client, readLaunch,
		func(ctx context.Context, _ core.IdentityID) (*core.ResumeSnapshot, error) {
			target, err := readTarget(ctx)
			if err != nil || target == nil || target.Identity != identity {
				return nil, err
			}
			return target, nil
		}, delay)
	prove, send := guard.prove, guard.send
	observer := runtime.Observer{Process: client.Process}
	probe := func(ctx context.Context, binding core.Binding) (core.EndpointProbe, error) {
		return client.ProbeBinding(ctx, ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID})
	}
	piProof := recordedIdleProof(probe, observer.Observe, observer.CallerAncestry)
	guard.prove = func(ctx context.Context, launch core.DigestLaunchFence) (bool, error) {
		if launch.Driver == "pi" && launch.Expected.Server.Host == "tmux" {
			return piProof(ctx, launch)
		}
		return prove(ctx, launch)
	}
	guard.send = func(ctx context.Context, launch core.DigestLaunchFence, text string, recheck idleRecheck) (ports.DeliveryOutcome, bool, error) {
		if launch.Driver == "pi" {
			outcome, started, fallback, err := tryIdleAdvisory(ctx, root, client.Process, probe, identity, launch.Expected, readTarget, build, text)
			if !fallback {
				return outcome, started, err
			}
			if ready, err := recheck(ctx); err != nil || !ready {
				return ports.DeliveryNotStarted, false, err
			}
		}
		return send(ctx, launch, text, recheck)
	}
	return guard
}

func tmuxIdleProof(probeBinding func(context.Context, ports.PaneRef) (core.EndpointProbe, error),
	proveMain func(context.Context, core.Identity, core.Binding, core.EndpointProbe) (runtime.BoundProvider, error), observer digestRuntimeObserver,
) idleProof {
	return func(ctx context.Context, launch core.DigestLaunchFence) (bool, error) {
		binding := launch.Expected
		agy := launch.Driver == core.DriverAgy
		if binding.Server.Host != "tmux" || binding.Session.RuntimeState != "running" {
			return false, nil
		}
		probe, err := probeBinding(ctx, ports.PaneRef{Server: binding.Server.Socket, PaneID: binding.PaneID})
		if err != nil {
			return false, err
		}
		identity := core.Identity{ID: binding.IdentityID}
		if agy {
			// Native idle_entry reaches tmux binding_runtime through host::driver::status.
			active, _ := core.EvaluateBinding(identity, &binding, probe)
			if active != core.BindingActive {
				return false, nil
			}
			return agyDigestRuntimeLive(ctx, observer, binding.Session)
		}
		provider, err := proveMain(ctx, identity, binding, probe)
		key := binding.Session.Runtime
		return provider.Name == string(launch.Driver) && uint64(provider.Incarnation.PID) == key.PID &&
			provider.Incarnation.Start == key.StartIdentity, err
	}
}

// NonTmuxLaunchGuard verifies the host's saved pane and live runtime
// before the claim and again before the named check sends its checklist.
func NonTmuxLaunchGuard(root home.Root, identity core.Identity, readLaunch func(context.Context, core.IdentityID) (*core.DigestLaunchFence, error),
	readTarget func(context.Context) (*core.ResumeSnapshot, error), build string, delay time.Duration,
) LaunchGuard {
	return nonTmuxLaunchGuard(root, identity, readLaunch, readTarget, build, delay, process.Runner{})
}

func nonTmuxLaunchGuard(root home.Root, identity core.Identity, readLaunch func(context.Context, core.IdentityID) (*core.DigestLaunchFence, error),
	readTarget func(context.Context) (*core.ResumeSnapshot, error), build string, delay time.Duration, runner ports.Process,
) LaunchGuard {
	observer := runtime.Observer{Process: runner}
	probe := func(ctx context.Context, binding core.Binding) (core.EndpointProbe, error) {
		if binding.Server.Host == "pty" {
			return pty.SnapshotMember(ctx, root, binding)
		}
		// A missing pane start alone does not refute the recorded PID and
		// marker. The idle proof samples the runtime and owner separately.
		return host.SnapshotExternalBinding(ctx, root, runner, binding)
	}
	return LaunchGuard{
		ReadLaunch: readLaunch,
		headless:   func(ctx context.Context, b core.Binding) (bool, error) { return pty.Headless(ctx, root, identity, b) },
		prove:      nonTmuxIdleProof(probe, observer.Observe, observer.CallerAncestry),
		send: func(ctx context.Context, launch core.DigestLaunchFence, text string, recheck idleRecheck) (ports.DeliveryOutcome, bool, error) {
			binding := launch.Expected
			outcome, started, fallback, err := tryIdleAdvisory(ctx, root, runner, probe, identity, binding, readTarget, build, text)
			if !fallback {
				return outcome, started, err
			}
			if binding.Server.Host == "pty" {
				outcome, err := pty.DeliverMember(ctx, root, identity, binding, text, delay, false)
				return outcome, false, err
			}
			// SendExternal calls ready before the prompt and again only when
			// the prompt definitely sent nothing. LaunchGuard checked the first.
			first := true
			var recheckErr error
			outcome, err = host.SendExternal(ctx, root, runner, identity, binding, text, delay, false, func(ctx context.Context) bool {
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

func tryIdleAdvisory(ctx context.Context, root home.Root, runner ports.Process,
	probe func(context.Context, core.Binding) (core.EndpointProbe, error), identity core.Identity, binding core.Binding,
	readTarget func(context.Context) (*core.ResumeSnapshot, error), build, text string,
) (ports.DeliveryOutcome, bool, bool, error) {
	current, err := readTarget(ctx)
	if err != nil || !sameIdleTarget(current, identity, binding) {
		return ports.DeliveryNotStarted, false, false, err
	}
	enrolled, err := channel.EnrolledDriver(root, binding.ID)
	if err != nil {
		return ports.DeliveryNotStarted, false, false, err
	}
	driver := enrolled
	if driver == "" && current.PreferredDriver != nil {
		driver = *current.PreferredDriver
	}
	current, err = readTarget(ctx)
	if err != nil || !sameIdleTarget(current, identity, binding) {
		return ports.DeliveryNotStarted, false, false, err
	}
	if driver == core.DriverClaude || driver == core.DriverCodex || driver == "pi" {
		result := sendIdleAdvisory(ctx, root, runner, probe, identity, binding, driver, build, text)
		outcome, started, fallback := idleAdvisoryOutcome(result)
		if !fallback {
			return outcome, started, false, nil
		}
		current, err = readTarget(ctx)
		if err != nil || !sameIdleTarget(current, identity, binding) {
			return ports.DeliveryNotStarted, false, false, err
		}
	}
	return ports.DeliveryNotStarted, false, true, nil
}

func sameIdleTarget(current *core.ResumeSnapshot, identity core.Identity, binding core.Binding) bool {
	return current != nil && current.Identity == identity && reflect.DeepEqual(current.PriorBinding, &binding)
}

func sendIdleAdvisory(ctx context.Context, root home.Root, runner ports.Process,
	probe func(context.Context, core.Binding) (core.EndpointProbe, error), identity core.Identity, binding core.Binding,
	driver core.DriverName, build, text string,
) channel.PiSendResult {
	var endpoint core.EndpointProbe
	var err error
	if binding.Server.Host == "pty" {
		member, err := pty.ReadTerminalStateWithRunner(ctx, root, identity, binding, runner)
		if err != nil || member.Paused || member.Ended != nil || member.Shell {
			return channel.PiSendResult{}
		}
		endpoint = member.Probe
	} else {
		endpoint, err = probe(ctx, binding)
		if err != nil {
			return channel.PiSendResult{}
		}
	}
	state, pane := core.EvaluateBinding(identity, &binding, endpoint)
	if state != core.BindingActive || pane.Incarnation == nil || binding.PaneIncarnation == nil ||
		*pane.Incarnation != *binding.PaneIncarnation {
		return channel.PiSendResult{}
	}
	switch driver {
	case core.DriverClaude:
		return channel.PiSendResult{SendResult: channel.SendClaude(ctx, runner, channel.ClaudeDelivery{
			Root: root, Identity: identity, Binding: binding, Probe: endpoint, Content: text,
		})}
	case core.DriverCodex:
		return channel.PiSendResult{SendResult: channel.SendCodex(ctx, runner, channel.CodexDelivery{
			Root: root, Identity: identity, Binding: binding, Probe: endpoint, Content: text, Build: build,
		})}
	default:
		now := func() uint64 { return uint64(time.Now().UnixMilli()) }
		deadline := now() + uint64(channel.PiReceiptWindow.Milliseconds())
		return channel.SendPi(ctx, runner, channel.PiDelivery{
			Root: root, Identity: identity, Binding: &binding, Content: text, NowMs: now,
			Request: &channel.PiRequest{Attempt: wakeUUID(), DeadlineMs: &deadline},
		})
	}
}

// A native advisory's reported start is distinct from queue acceptance and
// an unacknowledged write. Neither outcome grants permission to paste.
func idleAdvisoryOutcome(result channel.PiSendResult) (outcome ports.DeliveryOutcome, started, fallback bool) {
	switch result.Outcome {
	case channel.SendUnsupported:
		return ports.DeliveryNotStarted, false, true
	case channel.SendQueued:
		return ports.DeliveryDelivered, result.Started, false
	case channel.SendUnacknowledged, channel.SendUncertain:
		return ports.DeliveryUncertain, false, false
	default:
		return ports.DeliveryNotStarted, false, false
	}
}

// Native host/driver.rs::status verifies the endpoint before binding_runtime.
// A failed host or process observation cannot establish readiness.
func nonTmuxIdleProof(probeBinding func(context.Context, core.Binding) (core.EndpointProbe, error),
	observe func(context.Context, int) (runtime.Observation, error), ancestry func(context.Context, int) ([]int, error),
) idleProof {
	prove := recordedIdleProof(probeBinding, observe, ancestry)
	return func(ctx context.Context, launch core.DigestLaunchFence) (bool, error) {
		binding := launch.Expected
		if binding.Server.Host == "" || binding.Server.Host == "tmux" {
			return false, nil
		}
		return prove(ctx, launch)
	}
}

// Native host/driver.rs::status checks endpoint presence, then tmux and other
// hosts use process/runtime.rs::binding_runtime for the recorded incarnation.
func recordedIdleProof(probeBinding func(context.Context, core.Binding) (core.EndpointProbe, error),
	observe func(context.Context, int) (runtime.Observation, error), ancestry func(context.Context, int) ([]int, error),
) idleProof {
	return func(ctx context.Context, launch core.DigestLaunchFence) (bool, error) {
		binding := launch.Expected
		probe, err := probeBinding(ctx, binding)
		if err != nil {
			return false, nil
		}
		state, _ := core.EvaluateBinding(core.Identity{ID: binding.IdentityID}, &binding, probe)
		if state != core.BindingActive {
			return false, nil
		}
		session := binding.Session
		live := func(key core.ProcessIncarnation) bool {
			if key.PID == 0 || key.PID > 1<<31-1 {
				return false
			}
			expected := runtime.Incarnation{PID: int(key.PID), Start: key.StartIdentity}
			actual, err := observe(ctx, expected.PID)
			return err == nil && actual.Match(expected) == runtime.Alive
		}
		if !live(*session.Runtime) {
			return false, nil
		}
		if session.RuntimeState != "running" {
			ended := session.RuntimeState == "ended" || (session.RuntimeState == "unknown" &&
				session.LastTransition != nil && *session.LastTransition == "ended")
			if !ended || binding.PanePID == 0 || binding.PanePID > 1<<31-1 {
				return false, nil
			}
			chain, err := ancestry(ctx, int(session.Runtime.PID))
			if err != nil || !slices.Contains(chain, int(binding.PanePID)) {
				return false, nil
			}
		}
		return session.LaunchOwner == nil || live(*session.LaunchOwner), nil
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
