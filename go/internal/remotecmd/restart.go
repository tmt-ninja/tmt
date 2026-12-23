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
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/operations"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func (c command) restartResult(outcome, reason string) error {
	if c.json {
		var why *string
		if reason != "" {
			why = &reason
		}
		return writeJSON(c.out, map[string]any{"outcome": outcome, "reason": why})
	}
	switch outcome {
	case "not-running":
		return nil
	case "restarted":
		return clistyle.WriteSuccess(c.out, c.terminal(), "Remote restarted in the background.")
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
	unknown := func() error { return c.restartResult("unconfirmed", "unknown") }
	s, err := c.client.RestartSnapshot(ctx)
	if err != nil {
		var e *remoteprotocol.Error
		if errors.As(err, &e) && e.Code == "REMOTE_SERVE_OUTDATED" {
			return c.restartResult("deferred", "legacy")
		}
		return unknown()
	}
	if s == nil {
		if _, _, err := remotestore.StoppedPort(ctx, c.root); err != nil {
			return unknown()
		}
		return c.restartResult("not-running", "")
	}
	if !s.Background {
		return c.restartResult("deferred", "foreground")
	}
	var stop atomic.Bool
	signals := extserve.RegisterSignals(&stop, true)
	defer signals.Close()
	port, err := c.candidate(ctx, s, &stop)
	if err != nil || stop.Load() {
		return c.restartResult("unconfirmed", "candidate")
	}
	stopping, err := c.client.RestartStop(ctx, s.WindowID)
	if err != nil {
		// A lost reply permits one observation, never a second mutation.
		_, _ = c.client.Status(ctx, control.Ordinary)
		return unknown()
	}
	if !stopping {
		return c.restartResult("deferred", "busy")
	}
	deadline, cancel := context.WithTimeout(ctx, control.StopWait)
	defer cancel()
	if remotestore.ConfirmStop(deadline, c.root) != nil {
		return unknown()
	}
	d, err := launchBackground(&port, &stop)
	if err != nil {
		return c.restartResult("unconfirmed", "startup")
	}
	if d.Address != s.Origin+s.Path || d.Window == s.WindowID {
		return unknown()
	}
	return c.restartResult("restarted", "")
}
