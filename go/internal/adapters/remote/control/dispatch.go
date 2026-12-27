package control

import (
	"bufio"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"net"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/line"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/objecthub"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func (s *Server) handle(c *net.UnixConn) {
	if c.SetReadDeadline(time.Now().Add(RequestWait)) != nil {
		return
	}
	r := bufio.NewReaderSize(c, LineBytes+1)
	d, err := readLine(r)
	if err != nil {
		return
	}
	ctx := context.Background()
	switch d.text("op") {
	case "pair":
		s.manual(ctx, c, r)
		return
	case "auto-pair":
		s.automatic(c, d)
		return
	case "approve", "cancel":
		v, err := s.approve(ctx, c, r, d)
		respond(c, v, err)
		return
	}
	v, err := s.dispatch(ctx, d)
	respond(c, v, err)
}
func (s *Server) dispatch(ctx context.Context, d document) (any, error) {
	cfg := s.cfg
	switch op := d.text("op"); op {
	case "network.invite":
		if cfg.Invites == nil {
			return nil, noNetworkEntry()
		}
		if !d.only("op", "input") {
			return nil, invalid()
		}
		var input remotestore.InviteRequest
		if json.Unmarshal(d["input"], &input, json.RejectUnknownMembers(true)) != nil {
			return nil, invalid()
		}
		return cfg.Invites.Issue(ctx, nil, input)
	case "network.confirm":
		if cfg.Invites == nil {
			return nil, noNetworkEntry()
		}
		if !d.only("op", "inviteId", "words") {
			return nil, invalid()
		}
		if err := cfg.Invites.Confirm(ctx, d.text("inviteId"), d.text("words")); err != nil {
			return nil, err
		}
		return row{"confirmed": true}, nil
	case "stop":
		if d.only("op") {
			cfg.Stop.Store(true)
			return row{"stopping": true}, nil
		}
	case "auto-cancel":
		if !d.only("op", "offerId") || d["offerId"].Kind() != '"' {
			return nil, remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Invalid automatic offer.")
		}
		cfg.Pairing.CancelAutomatic(d.text("offerId"))
		return row{"cancelled": true}, nil
	case "restart-snapshot":
		if cfg.Restart != nil && d.only("op") {
			v := row{"background": cfg.Restart.Background, "windowId": cfg.Pairing.WindowID(), "origin": cfg.Origin, "path": cfg.Prefix, "registrations": cfg.Restart.Registrations}
			// A launcher that does not know the field stops nothing.
			if cfg.Restart.Network.Listen != "" {
				v["network"] = cfg.Restart.Network
			}
			return v, nil
		}
	case "restart-stop":
		return s.restart(ctx, d)
	case "diagnostics":
		var ms uint64
		if !d.only("op", "sinceMs") || json.Unmarshal(d["sinceMs"], &ms) != nil || ms == 0 || ms > 86400000 {
			return nil, invalid()
		}
		if cfg.Diagnostics != nil {
			return cfg.Diagnostics(ms), nil
		}
	case "status":
		v := row{"running": true, "origin": cfg.Origin, "path": cfg.Prefix}
		switch {
		case d.only("op"):
			// Extensions read the other two forms strictly, and they use the
			// loopback entry only.
			if cfg.Invites != nil {
				v["origins"] = []string{cfg.Origin, cfg.Invites.Origin}
			}
			if cfg.Sharing != nil {
				if state := cfg.Sharing(); state != line.None {
					v["sharing"] = state
				}
			}
			return v, nil
		case d.only("op", "machine") && string(d["machine"]) == "true":
			v["machineId"] = cfg.Pairing.MachineID()
			return v, nil
		case d.only("op", "objects") && string(d["objects"]) == "true":
			if cfg.Objects == nil {
				v["objectChannels"] = (*objecthub.Service)(nil).Snapshot()
			} else {
				v["objectChannels"] = cfg.Objects.Snapshot()
			}
			return v, nil
		}
	case "members.list", "members.machines":
		delete(d, "op")
		return s.page(ctx, op, d)
	case "members.read", "members.mutate", "members.machine.mutate":
		if len(d) == 2 {
			var input document
			if json.Unmarshal(d["input"], &input) != nil || input == nil {
				return nil, invalid()
			}
			return s.member(ctx, op, input)
		}
	}
	return nil, remoteprotocol.NewError(unsupported, unknown)
}

// Keep offer -> live -> store ownership across admission. No observer can
// renew the budget or publish a stop after an observation error.
func (s *Server) restart(ctx context.Context, d document) (any, error) {
	cfg := s.cfg
	if cfg.Restart == nil {
		return nil, outdated()
	}
	if !cfg.Restart.Background || !d.only("op", "windowId") || d.text("windowId") != cfg.Pairing.WindowID() || cfg.Stop.Load() {
		return nil, socketError("restart owner changed; nothing was stopped")
	}
	if cfg.Approval == nil || cfg.Sessions == nil {
		return nil, socketError("restart activity observation unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, restartIdleWait)
	defer cancel()
	until, _ := ctx.Deadline()
	stopped, err := cfg.Pairing.WhileIdle(until, func() (bool, error) {
		return s.whileSessionsIdle(ctx, until, func() (bool, error) {
			if ctx.Err() != nil {
				return false, nil
			}
			if cfg.Objects == nil {
				return false, remoteprotocol.NewError("REMOTE_OBJECTS_UNAVAILABLE", "Object transfer observation is unavailable.")
			}
			published := false
			idle, err := cfg.Objects.WhileIdle(ctx, func() {
				if ctx.Err() == nil && time.Now().Before(until) {
					published = cfg.Stop.CompareAndSwap(false, true)
				}
			})
			if err != nil {
				if errors.Is(err, context.DeadlineExceeded) {
					return false, nil
				}
				return false, remoteprotocol.NewError("REMOTE_OBJECTS_UNAVAILABLE", "Object lifecycle observation is unavailable.")
			}
			return idle && published, nil
		})
	})
	if errors.Is(err, context.DeadlineExceeded) {
		return row{"stopping": false}, nil
	}
	if err != nil {
		return nil, err
	}
	return row{"stopping": stopped}, nil
}

// whileSessionsIdle covers both entries: a device that waits for its words, or
// a message in flight on either one, keeps this run.
func (s *Server) whileSessionsIdle(ctx context.Context, until time.Time, action func() (bool, error)) (bool, error) {
	if s.cfg.Invites == nil {
		return s.cfg.Sessions.WhileIdle(ctx, until, action)
	}
	network := s.cfg.Restart.NetworkSessions
	if network == nil {
		return false, socketError("restart activity observation unavailable")
	}
	return s.cfg.Invites.WhileIdle(until, func() (bool, error) {
		return s.cfg.Sessions.WhileIdle(ctx, until, func() (bool, error) {
			return network.WhileIdle(ctx, until, action)
		})
	})
}
func (s *Server) approve(ctx context.Context, c net.Conn, r *bufio.Reader, d document) (any, error) {
	a := s.cfg.Approval
	if a == nil || d["operationId"].Kind() != '"' {
		return nil, invalid()
	}
	id := d.text("operationId")
	if d.text("op") == "cancel" {
		return a.Cancel(ctx, id)
	}
	grant, preview, err := a.Preview(ctx, id)
	if err != nil {
		return nil, err
	}
	if err := respond(c, preview, nil); err != nil {
		return nil, socketError(err)
	}
	if err := c.SetReadDeadline(time.Now().Add(10 * time.Minute)); err != nil {
		return nil, socketError(err)
	}
	answer, err := readLine(r)
	var result jsontext.Value
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if !closed && err == nil && answer.only("op") && answer.text("op") == "confirm" {
		result, err = a.Confirm(ctx, id, grant)
	} else {
		result, err = a.Cancel(ctx, id)
	}
	if err != nil {
		return nil, err
	}
	var out document
	if json.Unmarshal(result, &out) != nil || out == nil {
		return nil, invalid()
	}
	out["event"] = jsontext.Value(`"ended"`)
	return out, nil
}
