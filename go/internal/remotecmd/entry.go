package remotecmd

import (
	"context"
	"sync/atomic"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// networkEntry is the second entry of one Remote process. It shares the store
// and the machine key with the loopback entry and nothing else: it has its own
// listener, origin, window, sessions and routes, so a grant or a cookie of one
// entry means nothing on the other. It has no mounts, no Core operations, no
// owner reads and no object channel.
type networkEntry struct {
	door     *door.Door
	site     *door.Site
	sessions *session.Sessions
	invites  *pairing.Invites
	binding  door.NetworkBinding
	wait     func() error
}

func openNetworkEntry(admission door.Admission, binding door.NetworkBinding, root string, store *remotestore.Store, machine remotestore.Machine, key remotestore.MachineKey, inputLimit int) (*networkEntry, error) {
	listener, err := admission.Network(binding)
	if err != nil {
		return nil, err
	}
	origin, prefix, window := listener.Origin, machine.RoutePrefix, remoteprotocol.NewID()
	routes, err := door.NewRoutes(inputLimit, prefix)
	if err != nil {
		listener.Close()
		return nil, err
	}
	sessions := session.New(session.Config{
		MachineID: machine.ID, WindowID: window, DoorOrigin: origin, CookiePath: prefix + "/x/",
		Key: key, Store: store, Idle: session.Idle,
		SessionLimit: func() *int { return remotestore.ReadSettingsOrDefault(root).SessionsPerDevice() },
	})
	invites := &pairing.Invites{Store: store, Machine: machine.ID, Window: window, Origin: origin, Prefix: prefix, Key: key.Public(), EndDevice: sessions.EndDevice}
	routes.WithSessions(sessions).WithInvites(invites)
	if binding.TLS == "direct" {
		routes.WithPeerLimit()
	}
	site := door.NewSite(routes, mount.Config{Root: root, Origin: origin, Prefix: prefix, Sessions: sessions}, door.NewPages(origin, machine.ID, window, prefix))
	return &networkEntry{door: listener, site: site, sessions: sessions, invites: invites, binding: binding}, nil
}

// start serves the entry until ctx ends. A listener that fails stops the whole
// process: a person must not believe that a dead entry is open.
func (n *networkEntry) start(ctx context.Context, store *remotestore.Store, stop *atomic.Bool) error {
	if err := store.BindOrigin(ctx, n.door.Origin, n.binding.ChangeOrigin); err != nil {
		return err
	}
	n.wait = n.door.Start(ctx, n.site, func() { stop.Store(true) })
	return nil
}

// close waits for a started entry, whose context has ended, and also releases
// one that never started.
func (n *networkEntry) close() error {
	if n.wait != nil {
		return n.wait()
	}
	n.site.Shutdown()
	return n.door.Close()
}
