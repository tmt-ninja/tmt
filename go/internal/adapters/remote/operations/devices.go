package operations

import (
	"context"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// Devices owns post-commit notification, never a live or store fence during delivery.
// An offline terminal supplies the leased store instead of running sessions.
type Devices struct {
	sessions *session.Sessions
	// network owns the sessions of the network entry, when one is open.
	network *session.Sessions
	offline *remotestore.Store
	wake    chan struct{}
}

func NewDevices(sessions *session.Sessions, offline *remotestore.Store) *Devices {
	return &Devices{sessions: sessions, offline: offline, wake: make(chan struct{}, 1)}
}

// WithNetwork adds the sessions of the network entry, so that a revocation
// ends them and the device list counts them.
func (d *Devices) WithNetwork(sessions *session.Sessions) { d.network = sessions }

func (d *Devices) activity(v *remotestore.ManagementView) error {
	if d.sessions == nil || len(v.Grants) == 0 {
		return nil
	}
	now, err := wallNow()
	if err != nil {
		return err
	}
	activities := d.sessions.ManagementActivity(v.Grants, now)
	if d.network != nil {
		for i, activity := range d.network.ManagementActivity(v.Grants, now) {
			if remoteprotocol.NetworkOrigin(v.Grants[i].Origin) {
				activities[i] = activity
			}
		}
	}
	for i, activity := range activities {
		v.Rows[i]["liveSessionCount"] = activity.Sessions
		v.Rows[i]["lastActivityAtMs"] = activity.Latest
	}
	return nil
}

func (d *Devices) committed(ctx context.Context, c remotestore.Change) {
	if d.sessions != nil {
		for _, id := range c.Clients {
			d.sessions.EndDevice(ctx, id)
			if d.network != nil {
				d.network.EndDevice(ctx, id)
			}
		}
	}
	if c.Changed {
		d.Wake()
	}
}

func (d *Devices) Wake() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// CommitGrant wakes the same snapshot worker as removal. A mount that was
// offline at revocation may be back by the time the replacement pairs.
// Keep all socket work outside the commit and the pairing acknowledgment.
func (d *Devices) CommitGrant(ctx context.Context, grant remoteprotocol.Grant, offer string, digest [32]byte) (string, error) {
	var member string
	err := d.WithStoreOnly(func(store *remotestore.Store) error {
		var err error
		member, err = store.CommitGrant(ctx, grant, offer, digest)
		return err
	})
	if err == nil {
		d.Wake()
	}
	return member, err
}

func (d *Devices) HasLiveBrowserGrant(ctx context.Context, key [32]byte, origin string, now uint64) (bool, error) {
	var live bool
	err := d.WithStoreOnly(func(store *remotestore.Store) error {
		var err error
		live, err = store.HasLiveBrowserGrant(ctx, key, origin, now)
		return err
	})
	return live, err
}

// WithStoreOnly resolves a terminal target against either a serving session
// store or an offline store already held under the same exclusive lease.
func (d *Devices) WithStoreOnly(action func(*remotestore.Store) error) error {
	if d.sessions != nil {
		return d.sessions.WithStoreOnly(action)
	}
	return action(d.offline)
}

func (d *Devices) LocalRead(ctx context.Context, in remotestore.ManagementInput) (map[string]any, error) {
	var v remotestore.ManagementView
	err := d.WithStoreOnly(func(s *remotestore.Store) error {
		var err error
		v, err = s.ManagementRead(ctx, nil, in)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := d.activity(&v); err != nil {
		return nil, err
	}
	if err := d.WithStoreOnly(func(s *remotestore.Store) error { return s.ValidateView(ctx, nil, v) }); err != nil {
		return nil, err
	}
	return v.Result, nil
}

func (d *Devices) Terminal(ctx context.Context, action func(*remotestore.Store) (remotestore.Change, error)) (map[string]any, error) {
	var change remotestore.Change
	apply := func(s *remotestore.Store) error {
		var err error
		change, err = action(s)
		return err
	}
	var err error
	if d.sessions != nil {
		err = d.sessions.WithTerminalStore(ctx, apply)
	} else {
		err = apply(d.offline)
	}
	if err != nil {
		return nil, err
	}
	d.committed(ctx, change)
	return change.Result, nil
}

func deviceEvent(g remoteprotocol.Grant) map[string]any {
	event := map[string]any{"type": "device.revoked", "deviceId": g.ClientID, "grantRevision": g.Revision}
	if !g.Disabled {
		event["type"] = "device.renamed"
		event["name"] = g.Name
	}
	return event
}

func replayDelay(ack bool, retry *time.Duration) time.Duration {
	if ack {
		*retry = time.Second
		return 5 * time.Second
	}
	delay := *retry
	*retry = min(2*delay, 30*time.Second)
	return delay
}

// RunEvents runs synchronously in the serve owner's joined worker. R6b supplies
// the bounded mount call. Replaying successful snapshots repairs socket swaps.
func (d *Devices) RunEvents(ctx context.Context, deliver func(context.Context, map[string]any) bool) {
	retry := time.Second
	for ctx.Err() == nil {
		var grants []remoteprotocol.Grant
		err := d.WithStoreOnly(func(s *remotestore.Store) error {
			var err error
			grants, err = s.Grants(ctx)
			return err
		})
		ack := err == nil
		for _, g := range grants {
			if ctx.Err() != nil {
				return
			}
			if remoteprotocol.NetworkOrigin(g.Origin) {
				continue
			}
			if !deliver(ctx, deviceEvent(g)) {
				ack = false
			}
		}
		timer := time.NewTimer(replayDelay(ack, &retry))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-d.wake:
			timer.Stop()
		case <-timer.C:
		}
	}
}
