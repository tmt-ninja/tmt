package colabcmd

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/extstate"
)

func (c *command) settings(ctx context.Context, args []string) error {
	args = withoutJSON(args)
	if len(args) == 2 && args[0] == "page-store" && args[1] == "dry-run" {
		report, err := serve.CheckPages(ctx, c.root, c.exe)
		if err != nil {
			return err
		}
		return c.print(report)
	}
	invalid := fmt.Errorf("%w: expected settings [open on|off | agent-pages on|off | page-expiry DAYS|off|default | page-store on|off|dry-run|remove-backup]", errInputInvalid)
	if len(args) == 1 && args[0] == "page-expiry" {
		args = nil
	}
	var key string
	var value any
	var rollback *serve.RollbackReport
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
		case "page-store":
			if args[1] != "on" && args[1] != "off" && args[1] != "remove-backup" {
				return invalid
			}
			var err error
			rollback, err = serve.SwitchPages(ctx, c.root, c.exe, c.core, args[1])
			if err != nil {
				return err
			}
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
	var raw []byte
	if key == "" {
		raw = readSettings(c.root)
	} else {
		layout, err := extstate.OpenLayout(c.root, "colab", []string{"settings.json"})
		if err != nil {
			return err
		}
		doc, err := extstate.New(c.root, filepath.Join(layout.Directory, "settings.json"), 4096, "tmt colab settings "+strings.Join(args, " "))
		if err != nil {
			return err
		}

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
		if err != nil {
			return err
		}
	}
	var fields object
	if json.Unmarshal(raw, &fields) != nil {
		fields = nil
	}
	out := object{"open": true, "source": "default", "agentPages": true, "pageExpiryDays": expiryDays(fields)}
	if v, ok := fields["open"].(bool); ok {
		out["open"] = v
		out["source"] = "settings.json"
	}
	if v, ok := fields["agentPages"].(bool); ok {
		out["agentPages"] = v
	}
	if v, ok := fields["defaultTemplate"].(string); ok && v != "" {
		out["defaultTemplate"] = v
	}
	if err := c.describePageStore(out); err != nil {
		return err
	}
	if len(args) == 2 && args[0] == "page-store" {
		out["next"] = "Start Colab with tmt colab serve."
		if rollback != nil {
			warning := "Some pages failed verification in space.db."
			if len(rollback.RecoveryPages) > 0 {
				out["recoveryPages"] = rollback.RecoveryPages
				warning += " For pages listed in recoveryPages, the only readable block copies are in pages.db. Keep pages.db and its key for recovery."
			}
			if len(rollback.UnreadablePages) > 0 {
				out["unreadablePages"] = rollback.UnreadablePages
				warning += " The pages listed in unreadablePages have no copy in pages.db and remain unchanged in space.db."
			}
			out["warning"] = warning + " Automatic removal of pages.db is disabled."
		} else if args[1] == "off" {
			out["warning"] = "Earlier texts and removed blocks cannot be restored if pages.db or its key is unavailable."
		}
	}
	return c.print(out)
}

func (c *command) pageStore() (since uint64, stopped bool) {
	var settings struct {
		PageStore uint64 `json:"pageStore"`
	}
	if json.Unmarshal(readSettings(c.root), &settings) != nil {
		return 0, false
	}
	stop := serve.ReadPageStoreState(c.root).Stopped
	return settings.PageStore, stop != nil && uint64(stop.AtMS) >= settings.PageStore
}

// describePageStore says whether the page store takes new pages, and if not why.
func (c *command) describePageStore(out object) error {
	since, stopped := c.pageStore()
	state := serve.ReadPageStoreState(c.root)
	if !stopped {
		state.Stopped = nil
	}
	var receipt struct {
		Move *serve.PageMove `json:"pageMove"`
	}
	if err := json.Unmarshal(readSettings(c.root), &receipt); err != nil && since > 0 {
		return err
	}
	if since == 0 && state == (serve.PageStoreState{}) && receipt.Move == nil {
		out["pageStore"] = object{"state": "off"}
		return nil
	}
	store := object{"state": "on"}
	if m := receipt.Move; m != nil {
		store["move"] = m
		if folder, expires := m.Backup(c.root); folder != "" {
			store["backup"] = folder
			store["removeBackupAt"] = expires.Format(time.RFC3339)
		}
	}
	switch {
	case since == 0:
		store["state"] = "off"
	case state.Problem != "":
		store["state"], store["problem"] = "closed", state.Problem
	case state.Stopped != nil:
		store["state"] = "stopped"
	}
	if since > 0 {
		store["sinceMs"] = since
	}
	if state.Stopped != nil {
		store["stopped"] = state.Stopped
	}
	key, err := serve.PageStoreKey(c.root)
	if err != nil {
		return err
	}
	store["keyFile"] = key.Path
	out["pageStore"] = store
	return nil
}

func readSettings(root string) []byte {
	layout, err := extstate.ExistingLayout(root, "colab", []string{"settings.json"})
	if err != nil || layout == nil {
		return nil
	}
	doc, err := extstate.New(root, filepath.Join(layout.Directory, "settings.json"), 4096, "tmt colab settings")
	if err != nil {
		return nil
	}
	raw, err := doc.Read()
	if err != nil {
		return nil
	}
	return raw
}

func expiryDays(fields object) *uint64 {
	if fields["pageExpiry"] == "off" {
		return nil
	}
	days := uint64(180)
	if v, ok := fields["pageExpiry"].(float64); ok && v >= 1 && v <= 3650 && v == float64(int(v)) {
		days = uint64(v)
	}
	return &days
}
