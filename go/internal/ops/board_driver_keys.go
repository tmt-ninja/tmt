package ops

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
	key := "set up"
	if setup {
		mark = "◆"
	} else {
		key = *keys.ReturnKey
	}
	if keys.Driver == KeyHosted && key == "C-g" {
		key = "^G"
	}
	return &topBarDriver{full: mark + " " + name + " · " + key + " " + arrow, compact: mark + " " + name, setup: setup}
}

// terminalKeysOpen is the keys menu or setup form being open.
func (a *boardApp) terminalKeysOpen() bool {
	return a.menu != nil && a.menu.title == "Terminal keys"
}
