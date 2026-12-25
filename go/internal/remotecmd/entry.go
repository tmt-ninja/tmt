package remotecmd

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/control"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objecthub"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// networkEntry is the second entry of one Remote process. It shares the store
// and the machine key with the loopback entry and nothing else: it has its own
// listener, origin, window, sessions and routes, so a grant or a cookie of one
// entry means nothing on the other. It has no Core operations and no owner
// reads. Colab is mounted only in a build with networkColab, behind a proxy,
// and only for the owner's confirmed browser.
type networkEntry struct {
	door     *door.Door
	routes   *door.Routes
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

// kept is the binding that a restart opens again: the port that was bound, and
// paths that mean the same from any folder.
func (n *networkEntry) kept() (door.NetworkBinding, error) {
	b := n.binding
	b.Listen, b.ChangeOrigin = n.door.Addr().String(), false
	for _, path := range []*string{&b.Cert, &b.Key} {
		if *path == "" {
			continue
		}
		absolute, err := filepath.Abs(*path)
		if err != nil {
			return b, err
		}
		*path = absolute
	}
	return b, nil
}

// entryRecordBytes bounds the record of an entry.
const entryRecordBytes = 2048

// rememberEntry keeps the entry b in place of an earlier one. When b cannot be
// kept, the earlier one goes too: its command would open something else.
func rememberEntry(ctx context.Context, store *remotestore.Store, b door.NetworkBinding) error {
	raw, err := json.Marshal(b)
	if err == nil && rememberedEntry(string(raw)) == nil {
		err = errors.New("the options of the network entry are too long to keep")
	}
	if err == nil {
		err = store.RememberEntry(ctx, string(raw))
	}
	if err != nil {
		return errors.Join(err, store.ForgetEntry(ctx))
	}
	return nil
}

// rememberedEntry reads the record of the last entry. A record that serve would
// not take as its options, or that is too long, counts as none.
func rememberedEntry(raw string) *door.NetworkBinding {
	var b door.NetworkBinding
	if raw == "" || len(raw) > entryRecordBytes || json.Unmarshal([]byte(raw), &b) != nil || b.Check() != nil {
		return nil
	}
	return &b
}

// serveCommand is the whole command that opens the entry b again.
func serveCommand(b door.NetworkBinding) string {
	command := "tmt remote serve --background"
	values := bindingFlags(&b)
	for _, flag := range slices.Sorted(maps.Keys(values)) {
		if v := *values[flag]; v != "" {
			command += " " + flag + " " + clistyle.ShellWord(v)
		}
	}
	return command
}

// reopenStep tells how to open the entry b, which is closed now. Nothing opens
// one by itself after a stop, after Remote was turned off or after a reboot.
func reopenStep(out io.Writer, b *door.NetworkBinding) error {
	if b == nil {
		return nil
	}
	_, err := fmt.Fprintln(out, "The network entry at "+b.PublicOrigin+" is closed. To open it again, stop Remote if it runs (tmt remote stop), then run:\n  "+serveCommand(*b))
	if err != nil {
		return err
	}
	return tailscaleOff(out, *b)
}

// openEntry is the network entry of the running Remote, or nil. It serves a
// message only: whoever asks goes on without an answer.
func openEntry(ctx context.Context, client control.Client) *door.NetworkBinding {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if s, err := client.RestartSnapshot(ctx); err == nil && s != nil && s.Network != nil && s.Network.Check() == nil {
		return s.Network
	}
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
