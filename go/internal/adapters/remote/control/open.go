package control

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

type PageOpen struct {
	Version int    `json:"version"`
	Link    string `json:"link"`
	Opened  bool   `json:"opened"`
	State   string `json:"state"`
}
type OpenOptions struct {
	Open, NoOpen, Setting, JSON                   bool
	Terminal, CI, Agent, Linux, WSL, Display, SSH bool
	// Resolve the platform opener before requesting an offer. Only this
	// callback ever receives the private fragment.
	Launch func(string) error
}

// Allowed applies the shared opener policy before resolving a program or
// creating a browser offer. Manual pairing suppresses JSON opening separately.
func (o OpenOptions) Allowed() bool {
	return !o.NoOpen && (o.Open || !o.JSON && o.Setting && o.Terminal && !o.CI && !o.Agent && (o.Display || !o.SSH && (!o.Linux || o.WSL)))
}

type ownerControl interface {
	Status(context.Context, Projection) (map[string]jsontext.Value, error)
	Request(context.Context, any) (map[string]jsontext.Value, error)
}

func OpenPage(ctx context.Context, c ownerControl, target string, o OpenOptions) (PageOpen, error) {
	var result PageOpen
	if !door.ValidOpen(target) {
		return result, remoteprotocol.NewError("REMOTE_INPUT_INVALID", "Invalid remote target.")
	}
	status, err := c.Status(ctx, Ordinary)
	if err != nil {
		return result, err
	}
	if status == nil {
		return result, notRunning()
	}
	var origin string
	if json.Unmarshal(status["origin"], &origin) != nil || origin == "" {
		return result, outdated()
	}
	result = PageOpen{Version: 1, Link: origin + target, State: "skipped"}
	if !o.Allowed() {
		return result, nil
	}
	if o.Launch == nil {
		result.State = "no-opener"
		return result, nil
	}
	answer, err := c.Request(ctx, map[string]string{"op": "auto-pair", "target": target})
	var id string
	cancel := func() {
		if id != "" {
			_, _ = c.Request(ctx, map[string]string{"op": "auto-cancel", "offerId": id})
		}
	}
	link := result.Link
	if err != nil {
		var e *remoteprotocol.Error
		if !errors.As(err, &e) || e.Code != "REMOTE_PAIRING_BUSY" {
			if e != nil && e.Code == "REMOTE_CONTROL_UNSUPPORTED" {
				return result, outdated()
			}
			return result, remoteprotocol.NewError("REMOTE_OPEN_UNAVAILABLE", "Could not get the browser link ready, so nothing was opened. Try again.")
		}
	} else {
		if json.Unmarshal(answer["offerId"], &id) != nil || !remoteprotocol.CoreID(id) {
			return result, outdated()
		}
		if json.Unmarshal(answer["link"], &link) != nil {
			cancel()
			return result, outdated()
		}
		code, ok := strings.CutPrefix(link, origin+"/remote/pair#auto=")
		if _, err := remoteprotocol.ParsePairingCode(code); !ok || len(code) != 26 || err != nil {
			cancel()
			return result, outdated()
		}
	}
	result.Opened = o.Launch(link) == nil
	if result.Opened {
		result.State = "opened"
	} else {
		cancel()
		result.State = "failed"
	}
	return result, nil
}
