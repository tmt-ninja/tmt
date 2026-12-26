package remotecmd

import (
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/extserve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/control"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/line"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objecthub"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objects"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/operations"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/extobjects"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func inputLimit(raw []byte) (int, error) {
	var v struct {
		Version int `json:"version"`
		Limits  struct {
			Input  int `json:"inputBytes"`
			Output int `json:"outputBytes"`
		} `json:"limits"`
	}
	if json.Unmarshal(raw, &v) != nil || v.Version != 1 || v.Limits.Output <= 0 || v.Limits.Output > operations.OutputLimit {
		return 0, remoteprotocol.NewError("REMOTE_CORE_UNAVAILABLE", "Core advertised an unsupported protocol or output bound.")
	}
	if v.Limits.Input <= 0 || v.Limits.Input > door.CoreInputBytes {
		return 0, remoteprotocol.NewError("REMOTE_CORE_UNAVAILABLE", "Core did not advertise a valid input bound.")
	}
	return v.Limits.Input, nil
}

func foreground(opts serveOptions, out, stderr *os.File, stop *atomic.Bool, h *extserve.Handoff) error {
	core, err := operations.DiscoverCore()
	if err != nil {
		return err
	}
	raw, err := core.Capabilities(stop.Load)
	if err != nil {
		return err
	}
	limit, err := inputLimit(raw)
	if err != nil {
		return err
	}
	if stop.Load() {
		return &handshake.Cancelled
	}
	root, err := core.StorageRoot(stop.Load, time.Now().Add(operations.CoreCall))
	if err != nil {
		return err
	}
	if stop.Load() {
		return &handshake.Cancelled
	}
	admission, err := door.Admit(root)
	if err != nil {
		return err
	}
	var record func(*os.File) (func(error), error)
	if h != nil {
		record = diagnostic
	}
	return admission.WhileOn(stop, func(ctx context.Context) error {
		return remotestore.WithDoor(ctx, root, record, func(store *remotestore.Store, key remotestore.MachineKey, lease *os.File) (result error) {
			launch := invoke.LaunchOptions{Lifetime: lease}
			core := core.Serving(launch)
			machine, err := store.Machine(ctx)
			if err != nil {
				return err
			}
			port, remembered, err := store.RememberedPort(ctx)
			if err != nil {
				return err
			}
			if opts.port != nil {
				port = *opts.port
			}
			if stop.Load() {
				return &handshake.Cancelled
			}
			listener, err := admission.Loopback(int(port))
			if err != nil {
				var refusal *remoteprotocol.Error
				if opts.port == nil && remembered && errors.As(err, &refusal) && refusal.Code == "REMOTE_PORT_BUSY" {
					return extserve.NewStartupError(refusal.Code, fmt.Sprintf("Remote's port %d is in use", port)).WithHint("stop what is using it to keep this browser paired, or run tmt remote serve --port <n> and pair again")
				}
				return err
			}
			defer listener.Close()
			if err := store.ForgetSessions(ctx); err != nil {
				return err
			}
			var network *networkEntry
			if opts.network.Listen != "" {
				if network, err = openNetworkEntry(admission, opts.network, root, store, machine, key, limit); err != nil {
					return err
				}
				defer func() { result = errors.Join(result, network.close()) }()
			}
			origin, prefix, window := listener.Origin, machine.RoutePrefix, remoteprotocol.NewID()
			sessions := session.New(session.Config{
				MachineID: machine.ID, WindowID: window, DoorOrigin: origin, CookiePath: prefix + "/x/",
				Key: key, Store: store, Idle: session.Idle,
				SessionLimit: func() *int { return remotestore.ReadSettingsOrDefault(root).SessionsPerDevice() },
			})
			devices := operations.NewDevices(sessions, nil)
			var invites *pairing.Invites
			if network != nil {
				devices.WithNetwork(network.sessions)
				invites = network.invites
			}
			pair := pairing.New(machine.ID, window, key.Public(), origin, devices).WithAutoPairNotice(stderr)
			ops := operations.New(core, stop.Load, limit, devices)
			approval := operations.NewApproval(sessions, ops)
			routes, err := door.NewRoutes(limit, prefix)
			if err != nil {
				return err
			}
			routes.WithPairing(pair).WithSessions(sessions).WithMessages(session.NewMessageService(sessions, limit, ops))
			if err := approval.CancelPending(ctx); err != nil {
				return err
			}
			defer func() { result = errors.Join(result, approval.CancelPending(context.WithoutCancel(ctx))) }()
			cfg := mount.Config{Root: root, Origin: origin, Prefix: prefix, Sessions: sessions}
			warn := func(msg string) {
				_ = clistyle.WriteWarning(stderr, clistyle.OutputTerminal(stderr, false, nil), msg, "")
			}
			setup, cancel := context.WithTimeout(ctx, control.ServeStartup)
			hub, err := objecthub.Open(setup, store, strings.TrimPrefix(origin, "http://"), prefix)
			cancel()
			if err != nil {
				code := objects.ErrUnavailable.Error()
				if errors.Is(err, objects.ErrUnsupported) {
					code = objects.ErrUnsupported.Error()
				}
				if errors.Is(err, remotestore.ErrUnsafeObjects) {
					code = remotestore.ErrUnsafeObjects.Error()
				}
				warn("Object storage unavailable: " + code)
			}
			if hub != nil {
				defer func() { result = errors.Join(result, hub.Close()) }()
				cfg.ObjectRead = hub.ServeRead
				cfg.Prepare = prepareOrigin(hub, sessions)
			}
			if network != nil {
				network.open(root, hub)
			}
			// The clock must come back also while nobody uses an agent or a board.
			defer door.Every(ctx, time.Minute, func() { core.EnsureClock(stop.Load) })()
			// Goes out only, and ends with the door: it lets nothing in.
			sharing := line.New(func() (line.Target, error) { return sharingTarget(root) })
			defer door.Beside(ctx, sharing.Run)()
			site := door.NewSite(routes, cfg, door.NewPages(origin, machine.ID, window, prefix).WithPairing(pair))
			site.Reads = door.NewReads(core.Executable())
			site.Reads.Launch = launch
			site.Diagnostics = &door.Diagnostics{}
			if stop.Load() {
				return &handshake.Cancelled
			}
			restart := &control.RestartView{Background: h != nil, Registrations: mount.Registrations()}
			var lastEntry *door.NetworkBinding
			if network != nil {
				if restart.Network, err = network.kept(); err != nil {
					return err
				}
				restart.NetworkSessions = network.sessions
			} else if raw, err := store.RememberedEntry(ctx); err == nil {
				// The record serves a message only and never ends a start.
				lastEntry = rememberedEntry(raw)
			}
			server, err := control.Bind(store, control.Config{
				Origin: origin, Prefix: prefix, Invites: invites, Pairing: pair, Sessions: sessions,
				Devices: devices, Approval: approval, Stop: stop, Objects: hub,
				Diagnostics: site.Diagnostics.Snapshot, ValidTarget: door.ValidOpen,
				Restart: restart, Sharing: sharing.State,
			})
			if err != nil {
				return err
			}
			return listener.Serve(ctx, site, server, devices.RunEvents, func(ctx context.Context) error {
				if hub != nil {
					hub.Startup(ctx, func(_ string, err error) {
						if !objecthub.ListenerAbsent(err) {
							warn("attachments are unavailable: Colab couldn't connect to Remote's file transfer")
						}
					})
				}
				if stop.Load() || ctx.Err() != nil {
					return &handshake.Cancelled
				}
				if err := store.RememberPort(ctx, uint16(listener.Addr().Port)); err != nil {
					return err
				}
				if stop.Load() {
					return &handshake.Cancelled
				}
				ready := descriptor{Address: origin + prefix, Binding: "loopback-http", Machine: machine.ID, Profile: "local-v1", Calls: 2, State: "ready", Window: window}
				if network != nil {
					if err := network.start(ctx, store, stop); err != nil {
						return err
					}
					if err := rememberEntry(ctx, store, restart.Network); err != nil {
						warn("after a stop, Remote cannot tell how this network entry was opened: keep the command that you ran")
					}
					ready.NetworkAddress = network.door.Origin + prefix
				}
				if h != nil {
					if err := h.Ready(ready.withLastEntry(lastEntry)); err != nil {
						return err
					}
					return nil
				}
				ready.LastEntry = lastEntry
				return publish(out, ready, opts, false)
			})
		})
	})
}

func prepareOrigin(hub *objecthub.Service, sessions *session.Sessions) func(context.Context, string, *session.OwnerBinding) (string, mount.Ticket) {
	return func(ctx context.Context, name string, binding *session.OwnerBinding) (string, mount.Ticket) {
		if !hub.Ensure(ctx, name) {
			return "", nil
		}
		var owner *objecthub.OwnerBinding
		if binding != nil {
			id, err := extobjects.ParseUuid4(binding.DeviceID)
			if err != nil {
				return "", nil
			}
			owner = &objecthub.OwnerBinding{DeviceID: id, GrantRevision: binding.GrantRevision, Current: func() (bool, error) { return sessions.Current(context.Background(), *binding) }}
		}
		t := hub.Pending(name, owner)
		if t == nil {
			return "", nil
		}
		return t.ID().String(), t
	}
}
