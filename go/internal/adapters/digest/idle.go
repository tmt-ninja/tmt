package digest

import (
	"context"
	"reflect"
	"sync/atomic"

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
	return &PreparedDelivery{
		Launch: *launch,
		Send: func(ctx context.Context, text string) (ports.DeliveryOutcome, bool, error) {
			if used.Swap(true) {
				return ports.DeliveryNotStarted, false, nil
			}
			ready, err := recheck(ctx)
			if err != nil || !ready {
				return ports.DeliveryNotStarted, false, err
			}
			return g.send(ctx, *launch, text, recheck)
		},
	}, nil
}

func (g LaunchGuard) verified(ctx context.Context, id core.IdentityID) (*core.DigestLaunchFence, error) {
	launch, err := g.ReadLaunch(ctx, id)
	if err != nil || launch == nil {
		return nil, err
	}
	b := launch.Expected
	session := b.Session
	if b.IdentityID != id || b.Server.Socket == "" ||
		session.RuntimeState != "running" || session.Runtime == nil || session.LaunchOwner == nil ||
		session.ProviderSessionID == nil || *session.ProviderSessionID != launch.ProviderSession || launch.ProviderSession == "" ||
		!launch.Driver.Valid() || session.PlainProgram != nil {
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
