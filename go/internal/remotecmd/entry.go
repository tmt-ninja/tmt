package remotecmd

import (
	"context"
	"sync/atomic"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objecthub"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// networkEntry is the second entry of one Remote process. It shares the store
// and the machine key with the loopback entry and nothing else: it has its own
// listener, origin, window, sessions and routes, so a grant or a cookie of one
// entry means nothing on the other. It has no Core operations and no owner
// reads. Colab is mounted only in a build with networkColab, behind a proxy,
// for the owner's confirmed browser and, on a hub, for the people that the
// owner invited.
type networkEntry struct {
	door     *door.Door
	routes   *door.Routes
	site     *door.Site
	sessions *session.Sessions
	invites  *pairing.Invites
	binding  door.NetworkBinding
	wait     func() error
}

func openNetworkEntry(admission door.Admission, binding door.NetworkBinding, hub bool, root string, store *remotestore.Store, machine remotestore.Machine, key remotestore.MachineKey, inputLimit int) (*networkEntry, error) {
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
	invites := &pairing.Invites{Store: store, Machine: machine.ID, Window: window, Origin: origin, Prefix: prefix, Key: key.Public(), EndDevice: sessions.EndDevice, Hub: hub}
	routes.WithSessions(sessions).WithInvites(invites)
	if binding.TLS == "direct" {
		routes.WithPeerLimit()
	}
	return &networkEntry{door: listener, routes: routes, sessions: sessions, invites: invites, binding: binding}, nil
}

// open completes the routes. Both entries share the object hub, which knows a
// reader by its own session, never by an address.
func (n *networkEntry) open(root string, hub *objecthub.Service) {
	colab := carriesColab(networkColab, n.binding)
	cfg := mount.Config{Root: root, Origin: n.door.Origin, Prefix: n.invites.Prefix, Sessions: n.sessions, OwnerOnly: colab}
	if colab && hub != nil {
		cfg.ObjectRead = hub.ServeRead
		cfg.Prepare = prepareOrigin(hub, n.sessions)
	}
	n.site = door.NewSite(n.routes, cfg, door.NewPages(cfg.Origin, n.invites.Machine, n.invites.Window, cfg.Prefix))
}

// carriesColab reports whether an entry mounts Colab. A page needs its
// WebSocket, and a direct TLS listener has no upgrade.
func carriesColab(built bool, binding door.NetworkBinding) bool {
	return built && binding.TLS == "proxy"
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
	if n.site != nil {
		n.site.Shutdown()
	}
	return n.door.Close()
}
