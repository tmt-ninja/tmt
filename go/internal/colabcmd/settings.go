package colabcmd

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/extstate"
)

func (c *command) settings(ctx context.Context, args []string) error {
	args = withoutJSON(args)
	invalid := errors.New("expected settings [open on|off | agent-pages on|off | page-expiry DAYS|off|default]")
	var key string
	var value any
	if len(args) != 0 {
		if len(args) != 2 {
			return invalid
		}
		switch args[0] {
		case "open", "agent-pages":
			if args[1] != "on" && args[1] != "off" {
				return invalid
			}
			key = "open"
			if args[0] == "agent-pages" {
				key = "agentPages"
			}
			value = args[1] == "on"
		case "page-expiry":
			key = "pageExpiry"
			switch args[1] {
			case "off":
				value = "off"
			case "default":
			default:
				days, err := strconv.ParseUint(args[1], 10, 32)
				if err != nil || days == 0 || days > 3650 {
					return invalid
				}
				value = days
			}
		default:
			return invalid
		}
	}
	open := extstate.ExistingLayout
	if key != "" {
		open = extstate.OpenLayout
	}
	layout, err := open(c.root, "colab", []string{"settings.json"})
	if err != nil {
		return err
	}
	var raw []byte
	if layout != nil {
		doc, err := extstate.New(c.root, filepath.Join(layout.Directory, "settings.json"), 4096, "tmt colab settings "+strings.Join(args, " "))
		if err != nil {
			return err
		}
		if key == "" {
			raw, err = doc.Read()
		} else {
			err = doc.Update(ctx, func(current []byte) ([]byte, error) {
				var table map[string]json.RawMessage
				if json.Unmarshal(current, &table) != nil || table == nil {
					table = map[string]json.RawMessage{}
				}
				if value == nil {
					delete(table, key)
				} else {
					b, e := json.Marshal(value)
					if e != nil {
						return nil, e
					}
					table[key] = b
				}
				saved, e := json.Marshal(table)
				raw = saved
				return saved, e
			})
		}
		if err != nil {
			return err
		}
	}
	var fields object
	if json.Unmarshal(raw, &fields) != nil {
		fields = nil
	}
	out := object{"open": true, "source": "default", "agentPages": true, "pageExpiryDays": 180}
	if v, ok := fields["open"].(bool); ok {
		out["open"] = v
		out["source"] = "settings.json"
	}
	if v, ok := fields["agentPages"].(bool); ok {
		out["agentPages"] = v
	}
	if v, ok := fields["pageExpiry"].(float64); ok && v >= 1 && v <= 3650 && v == float64(int(v)) {
		out["pageExpiryDays"] = v
	} else if fields["pageExpiry"] == "off" {
		out["pageExpiryDays"] = nil
	}
	if v, ok := fields["defaultTemplate"].(string); ok && v != "" {
		out["defaultTemplate"] = v
	}
	return c.print(out)
}
