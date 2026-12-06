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

type idleProof func(context.Context, core.DigestLaunchFence) (bool, error)
type idleRecheck func(context.Context) (bool, error)

// LaunchGuard checks the stored session and verifies readiness on its host.
type LaunchGuard struct {
	ReadLaunch func(context.Context, core.IdentityID) (*core.DigestLaunchFence, error)
	prove      idleProof
	send       func(context.Context, core.DigestLaunchFence, string, idleRecheck) (ports.DeliveryOutcome, bool, error)
}

// Prepare pins the launch for the durable claim and rechecks it before delivery.
func (g LaunchGuard) Prepare(ctx context.Context, id core.IdentityID) (*PreparedDelivery, error) {
	launch, err := g.verified(ctx, id)
	if launch == nil || err != nil {
		return nil, err
	}
	recheck := func(ctx context.Context) (bool, error) {
		fresh, err := g.verified(ctx, id)
		return reflect.DeepEqual(fresh, launch), err
	}
	var used atomic.Bool
	send := func(ctx context.Context, text string, before func(context.Context) error) (ports.DeliveryOutcome, bool, error) {
		if used.Swap(true) {
			return ports.DeliveryNotStarted, false, nil
		}
		ready, err := recheck(ctx)
		if err != nil || !ready {
			return ports.DeliveryNotStarted, false, err
		}
		if before != nil {
			if err := before(ctx); err != nil {
				return ports.DeliveryNotStarted, false, err
			}
		}
		return g.send(ctx, *launch, text, recheck)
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
	// Non-tmux readiness can prove Pi's remembered lifecycle activity without
	// admitting Pi through the tmux launch proof.
	piNonTmux := launch.Driver == "pi" && b.Server.Host != "" && b.Server.Host != "tmux"
	if b.IdentityID != id || b.Server.Socket == "" ||
		session.Runtime == nil ||
		session.ProviderSessionID == nil || *session.ProviderSessionID != launch.ProviderSession || launch.ProviderSession == "" ||
		(launch.Driver != core.DriverAgy && !launch.Driver.Valid() && !piNonTmux) || session.PlainProgram != nil {
		return nil, nil
	}
	ready, err := g.prove(ctx, *launch)
	if err != nil || !ready {
		return nil, err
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
