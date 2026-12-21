package ops

import (
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// The held key observation for the board's terminal driver (hotkeys.rs
// KeyObservation) and the top bar's driver chip. Observing the driver,
// the keys menu and the setup form's writes join with the input port.

// KeyRow is one bound slot as the driver reports it.
type KeyRow struct {
	Slot, Label, Description string
	Taken                    bool
}

// KeyObservation is what the driver's keys are now.
type KeyObservation struct {
	Driver     KeyDriver
	Pane       *string
	ReturnKey  *string
	Rows       []KeyRow
	Settings   DriverKeys
	Configured bool
	ShowGuide  bool
}

// driverChip is the top bar's driver chip: the return key, or set up.
func (a *boardApp) driverChip() *topBarDriver {
	keys := a.driverKeys
	if keys == nil {
		return nil
	}
	mark, name := "⧉", "tmux"
	switch keys.Driver {
	case KeyHosted:
		mark, name = "▣", "hosted"
	case KeyHerdr:
		mark, name = "◫", "herdr"
	}
	arrow := "▾"
	if a.terminalKeysOpen() {
		arrow = "▴"
	}
	setup := keys.ReturnKey == nil
	key := "Set up"
	if action := a.bindings()["i"]; (a.tab == TabAgents || a.activityViewOpen()) && (action == nil || action.Retired) {
		key += "  i"
	}
	if setup {
		mark = "◆"
	} else {
		key = *keys.ReturnKey
	}
	if keys.Driver == KeyHosted && key == "C-g" {
		key = "^G"
	}
	compact := mark + " " + name
	if setup {
		compact = "Set up " + arrow
	}
	return &topBarDriver{full: mark + " " + name + " · " + key + " " + arrow, compact: compact, setup: setup}
}

// terminalKeysOpen is the keys menu or setup form being open.
func (a *boardApp) terminalKeysOpen() bool {
	return a.terminalKeys != nil || a.settings != nil && a.settings.host != nil || a.menu != nil && a.menu.title == "Terminal keys"
}

func (a *boardApp) showDriverKeys() {
	anchor := tui.NewRect(satSub16(a.screen.Right(), 1), a.screen.Y, 1, 1)
	if a.driverChipArea != nil {
		anchor = *a.driverChipArea
	}
	a.openDriverKeys(anchor)
	a.readDriverKeys()
}

// openDriverKeys opens the keys menu under the chip.
func (a *boardApp) openDriverKeys(anchor tui.Rect) {
	keys := a.driverKeys
	if keys == nil {
		return
	}
	if keys.ReturnKey == nil && a.menu == nil {
		a.editTerminalKey("back", true)
		return
	}
	a.allDriverKeys(anchor)
}

func (a *boardApp) allDriverKeys(anchor tui.Rect) {
	keys := a.driverKeys
	if keys == nil {
		return
	}
	driver := map[KeyDriver]string{KeyHosted: "TMT hosted", KeyTmux: "tmux", KeyHerdr: "Herdr"}[keys.Driver]
	heading := driver
	if keys.Pane != nil {
		heading = driver + " · Board pane " + singleLine(*keys.Pane)
	}
	entries := []boardMenuEntry{{label: heading, kind: choiceHeading}}
	selected := len(entries)
	for _, row := range keys.Rows {
		entry := boardMenuEntry{label: row.Label + " · " + singleLine(row.Description), id: "edit-driver-key:" + row.Slot}
		if row.Taken {
			entry.chip = &menuChip{glyph: "◆", role: clistyle.RoleWaiting}
		}
		entries = append(entries, entry)
	}
	if keys.ReturnKey == nil {
		entries = append(entries, boardMenuEntry{label: "Set up a return key", id: "setup-driver-keys"})
	}
	entries = append(entries, boardMenuEntry{key: hostActionKey, label: "Change what " + hostActionKey + " does on an agent", id: "host-action"})
	a.menu = &boardMenu{title: "Terminal keys", entries: entries, selected: selected, anchor: &anchor}
}

// All setup surfaces keep their right edge aligned to the toolbar chip.
func (a *boardApp) driverPanel(screen tui.Rect, limit uint16) tui.Rect {
	w := min(limit, screen.Width)
	right, top := screen.Right(), min(screen.Y+1, screen.Bottom())
	if chip := a.driverChipArea; chip != nil && !chip.IsEmpty() {
		if chip.Right() >= w+screen.X {
			right = chip.Right()
		}
		top = chip.Bottom()
	}
	return tui.NewRect(right-w, top, w, satSub16(screen.Bottom(), top))
}
