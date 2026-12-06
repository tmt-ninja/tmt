package digest

import (
	"context"
	"math"
	"reflect"
	"sync/atomic"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

type IdleHost interface {
	ProbeBinding(context.Context, ports.PaneRef) (core.EndpointProbe, error)
}

type IdleRuntime interface {
	ProveBoundMain(context.Context, core.Identity, core.Binding, core.EndpointProbe) (runtime.BoundProvider, error)
}

// LaunchGuard checks the stored session and its live foreground placement.
// ReadLaunch selects the exact session that meets the requested readiness.
// Send is the guarded Digest transport for the supplied exact launch.
type LaunchGuard struct {
	ReadLaunch func(context.Context, core.IdentityID) (*core.DigestLaunchFence, error)
	Host       IdleHost
	Runtime    IdleRuntime
	Send       func(context.Context, core.DigestLaunchFence, string) (ports.DeliveryOutcome, bool, error)
}

// Prepare pins the launch for the durable claim and rechecks it before delivery.
func (g LaunchGuard) Prepare(ctx context.Context, id core.IdentityID) (*PreparedDelivery, error) {
	launch, err := g.verified(ctx, id)
	if launch == nil || err != nil {
		return nil, err
	}
	var used atomic.Bool
	send := func(ctx context.Context, text string, before func(context.Context) error) (ports.DeliveryOutcome, bool, error) {
		if used.Swap(true) {
			return ports.DeliveryNotStarted, false, nil
		}
		fresh, err := g.verified(ctx, id)
		if err != nil || !reflect.DeepEqual(fresh, launch) {
			return ports.DeliveryNotStarted, false, err
		}
		if before != nil {
			if err := before(ctx); err != nil {
				return ports.DeliveryNotStarted, false, err
			}
		}
		return g.Send(ctx, *fresh, text)
	}
	return &PreparedDelivery{
		Launch: *launch,
		Send: func(ctx context.Context, text string) (ports.DeliveryOutcome, bool, error) {
			return send(ctx, text, nil)
		},
		sendAfterProof: send,
	}, nil
}

func (g LaunchGuard) verified(ctx context.Context, id core.IdentityID) (*core.DigestLaunchFence, error) {
	launch, err := g.ReadLaunch(ctx, id)
	if err != nil || launch == nil {
		return nil, err
	}
	b := launch.Expected
	session := b.Session
	agy := launch.Driver == core.DriverAgy
	if b.IdentityID != id || b.Server.Host != "tmux" || b.Server.Socket == "" ||
		session.RuntimeState != "running" || session.Runtime == nil || (!agy && session.LaunchOwner == nil) ||
		session.ProviderSessionID == nil || *session.ProviderSessionID != launch.ProviderSession || launch.ProviderSession == "" ||
		(!agy && !launch.Driver.Valid()) || session.PlainProgram != nil {
		return nil, nil
	}
	probe, err := g.Host.ProbeBinding(ctx, ports.PaneRef{Server: b.Server.Socket, PaneID: b.PaneID})
	if err != nil {
		return nil, err
	}
	identity := core.Identity{ID: id}
	if agy {
		// Native idle_entry reaches tmux binding_runtime through host::driver::status.
		// The admitted runtime and optional owner must be live by incarnation.
		active, _ := core.EvaluateBinding(identity, &b, probe)
		observer, ok := g.Runtime.(digestRuntimeObserver)
		if active != core.BindingActive || !ok {
			return nil, nil
		}
		live, err := agyDigestRuntimeLive(ctx, observer, session)
		if err != nil || !live {
			return nil, err
		}
	} else {
		// Binding ownership is keyed on the saved UUID. Renaming a member leaves
		// its existing marker valid.
		provider, err := g.Runtime.ProveBoundMain(ctx, identity, b, probe)
		if err != nil || provider.Name != string(launch.Driver) ||
			uint64(provider.Incarnation.PID) != session.Runtime.PID || provider.Incarnation.Start != session.Runtime.StartIdentity {
			return nil, err
		}
	}
	fresh, err := g.ReadLaunch(ctx, id)
	if err != nil || !reflect.DeepEqual(fresh, launch) {
		return nil, err
	}
	return launch, ctx.Err()
}

type digestRuntimeObserver interface {
	Observe(context.Context, int) (runtime.Observation, error)
}

func agyDigestRuntimeLive(ctx context.Context, observer digestRuntimeObserver, session core.BindingSessionState) (bool, error) {
	if session.RuntimeState != "running" || session.Runtime == nil {
		return false, nil
	}
	for _, expected := range []*core.ProcessIncarnation{session.Runtime, session.LaunchOwner} {
		if expected == nil {
			continue
		}
		if expected.PID == 0 || expected.PID > math.MaxInt32 {
			return false, nil
		}
		key := runtime.Incarnation{PID: int(expected.PID), Start: expected.StartIdentity}
		if !key.Valid() {
			return false, nil
		}
		observation, err := observer.Observe(ctx, key.PID)
		if err != nil || observation.Match(key) != runtime.Alive {
			return false, err
		}
	}
	return true, ctx.Err()
}
