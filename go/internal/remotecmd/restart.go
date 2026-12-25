package remotecmd

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"sync/atomic"

	"github.com/tmt-ninja/tmt/go/internal/adapters/extserve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/control"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/operations"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func (c command) restartResult(outcome, reason string, network *door.NetworkBinding) error {
	if c.json {
		var why *string
		if reason != "" {
			why = &reason
		}
		v := map[string]any{"outcome": outcome, "reason": why}
		if network != nil {
			v["networkOrigin"] = network.PublicOrigin
		}
		return writeJSON(c.out, v)
	}
	switch outcome {
	case "not-running":
		return nil
	case "restarted":
		message := "Remote restarted in the background."
		if network != nil {
			message += " Its network entry is open again at " + network.PublicOrigin + "."
		}
		return clistyle.WriteSuccess(c.out, c.terminal(), message)
	default:
		return clistyle.WriteWarning(c.out, c.terminal(), "Remote restart was not confirmed", "inspect tmt remote status before restarting manually")
	}
}

func (c command) candidate(ctx context.Context, s *control.Snapshot, stop *atomic.Bool) (uint16, error) {
	// A replacement that would be refused must not end the running door.
	if err := remotestore.CheckAccess(c.root); err != nil {
		return 0, err
	}
	core, err := operations.DiscoverCore()
	if err != nil {
		return 0, err
	}
	raw, err := core.Capabilities(stop.Load)
	if err != nil {
		return 0, err
	}
	if _, err := inputLimit(raw); err != nil {
		return 0, err
	}
	want, err := json.Marshal(mount.Registrations())
	regs := jsontext.Value(want)
	if err != nil || regs.Canonicalize() != nil || s.Registrations.Canonicalize() != nil || !bytes.Equal(regs, s.Registrations) {
		return 0, &handshake.Unconfirmed
	}
	return remotestore.ReplacementPort(ctx, c.root, s.Origin, s.Path)
}

func (c command) restart(ctx context.Context) error {
	unknown := func() error { return c.restartResult("unconfirmed", "unknown", nil) }
	s, err := c.client.RestartSnapshot(ctx)
	if err != nil {
		var e *remoteprotocol.Error
		if errors.As(err, &e) && e.Code == "REMOTE_SERVE_OUTDATED" {
			return c.restartResult("deferred", "legacy", nil)
		}
		return unknown()
	}
	if s == nil {
		if _, _, err := remotestore.StoppedPort(ctx, c.root); err != nil {
			return unknown()
		}
		return c.restartResult("not-running", "", nil)
	}
	if !s.Background {
		return c.restartResult("deferred", "foreground", nil)
	}
	var stop atomic.Bool
	signals := extserve.RegisterSignals(&stop, true)
	defer signals.Close()
	port, err := c.candidate(ctx, s, &stop)
	if err != nil || stop.Load() {
		return c.restartResult("unconfirmed", "candidate", nil)
	}
	stopping, err := c.client.RestartStop(ctx, s.WindowID)
	if err != nil {
		// A lost reply permits one observation, never a second mutation.
		_, _ = c.client.Status(ctx, control.Ordinary)
		return unknown()
	}
	if !stopping {
		return c.restartResult("deferred", "busy", nil)
	}
	deadline, cancel := context.WithTimeout(ctx, control.StopWait)
	defer cancel()
	if remotestore.ConfirmStop(deadline, c.root) != nil {
		return unknown()
	}
	// The entry of the run that ends here goes on; nothing else opens one.
	var network door.NetworkBinding
	if s.Network != nil {
		network = *s.Network
	}
	d, err := launchBinding(&port, &stop, network)
	if err != nil {
		return c.restartResult("unconfirmed", "startup", nil)
	}
	if d.Address != s.Origin+s.Path || d.Window == s.WindowID || (d.NetworkAddress != "") != (s.Network != nil) {
		return unknown()
	}
	return c.restartResult("restarted", "", s.Network)
}
