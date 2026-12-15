package ops

import (
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

const liveWindowMenu = "Pulse window"

func (a *boardApp) openLiveWindow(anchor tui.Rect) {
	current := a.liveWindowChoice()
	menu := &boardMenu{title: liveWindowMenu, anchor: &anchor, selected: int(current)}
	for i := range activityWindowArguments {
		w := ActivityWindow(i)
		label := w.liveLabel()
		if w == current {
			label += "  ✓"
		}
		menu.entries = append(menu.entries, boardMenuEntry{label: label, window: &w})
	}
	a.menu = menu
}

const liveWindowError = "Use 60s, 5m, 10m, 30m or 1h for board.live_window."

func parseLiveWindow(label string) (ActivityWindow, bool) {
	if label == "60s" {
		return ActivityMinute, true
	}
	w, ok := parseActivityWindow(label)
	return w, ok && w != ActivityMinute
}

func (w ActivityWindow) liveLabel() string {
	if w == ActivityMinute {
		return "60s"
	}
	return w.Argument()
}

func (a *boardApp) liveWindowChoice() ActivityWindow {
	if pending := a.leaderboard.pending; pending != nil {
		return *pending
	}
	if snapshot := a.snapshot(); snapshot != nil {
		return snapshot.Preferences.LiveWindow
	}
	return ActivityMinute
}
func (a *boardApp) liveWindow() TokenWindow { return a.liveWindowChoice().tokenWindow() }
func (a *boardApp) liveWindowLabel() string { return a.liveWindowChoice().liveLabel() }

func (a *boardApp) liveBoard() bool {
	return !a.asciiGlyphs && a.snapshot() != nil && !a.snapshot().Preferences.LiveBoardOff
}

// Compare the displayed values before using the settings writer. Its
// byte-level check covers races between this read and publication.
func (c *Config) saveLiveSetting(expected OpsPreferences, key string, window ActivityWindow) (OpsPreferences, *SquadError) {
	current, err := c.WorkspacePreferences()
	if err != nil {
		return current, err
	}
	if current.LiveBoardOff != expected.LiveBoardOff || current.LiveWindow != expected.LiveWindow {
		return current, invalidConfig("Live board settings changed. Reload before saving.")
	}
	var value string
	switch key {
	case "board.live_board":
		current.LiveBoardOff = !current.LiveBoardOff
		value = strconv.FormatBool(!current.LiveBoardOff)
	case "board.live_window":
		current.LiveWindow = window
		value = current.LiveWindow.liveLabel()
	default:
		return current, invalidConfig("Unknown live board setting.")
	}
	_, err = c.SetSetting(nil, key, value)
	return current, err
}

// While a write is on the lane, preview the latest choice immediately.
func (a *boardApp) chooseLiveWindow(window ActivityWindow) {
	if a.snapshot() == nil || window == a.liveWindowChoice() {
		return
	}
	waiting := a.leaderboard.pending != nil
	a.leaderboard.pending = &window
	a.leaderboard.page, a.flow.page = 0, 0
	if !waiting {
		a.changeLiveSetting("board.live_window")
	}
}

func (a *boardApp) changeLiveSetting(key string) {
	snapshot := a.snapshot()
	if snapshot == nil {
		return
	}
	expected := snapshot.Preferences
	window := a.liveWindowChoice()
	a.submit("Saving live board settings…", func(core *Core) func(*boardApp) {
		c, err := LoadConfig(core)
		var saved OpsPreferences
		if err == nil {
			saved, err = c.saveLiveSetting(expected, key, window)
		}
		return func(a *boardApp) {
			requested := a.liveWindowChoice()
			if key == "board.live_window" {
				a.leaderboard.pending = nil
			}
			if err != nil {
				a.say(err.Message)
				a.refreshWanted = true
				return
			}
			if snap := a.snapshot(); snap != nil {
				snap.Preferences.LiveWindow = saved.LiveWindow
				snap.Preferences.LiveBoardOff = saved.LiveBoardOff
			}
			if key == "board.live_window" {
				if requested != saved.LiveWindow {
					a.chooseLiveWindow(requested)
					return
				}
				a.say("Live window: " + saved.LiveWindow.liveLabel())
			} else {
				a.refreshWanted = true
				a.say("Live board setting saved.")
			}
		}
	})
}
