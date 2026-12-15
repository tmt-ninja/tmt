package ops

import (
	"slices"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

const liveWindowMenu = "Range"

func (a *boardApp) openLiveWindow(anchor tui.Rect) {
	current := a.liveWindowChoice()
	menu := &boardMenu{title: liveWindowMenu, anchor: &anchor, selected: int(current)}
	d := newChartDropdown(a.chart, chartFocusRange)
	for i, entry := range d.entries {
		w := ActivityWindow(i)
		label := entry.label
		if w == current {
			label += "  ✓"
		}
		menu.entries = append(menu.entries, boardMenuEntry{label: label, window: &w})
	}
	a.menu = menu
}

const liveWindowError = "Use 60s, 5m, 10m, 30m, 1h, 3h, 6h, 1d, 7d or 30d for board.live_window."

func parseLiveWindow(label string) (ActivityWindow, bool) {
	for i, m := range chartRange {
		if chartRangeLabel(m) == label {
			return ActivityWindow(i), true
		}
	}
	return 0, false
}

func (w ActivityWindow) liveLabel() string { return w.tokRange().Argument() }
func (w ActivityWindow) tokRange() TokRange {
	return [...]TokRange{TokMinute, TokFiveMinutes, TokTenMinutes, TokThirtyMinutes, TokHour, TokThreeHours, TokSixHours, TokDay, TokWeek, TokMonth}[w]
}

func (a *boardApp) syncChartRange() {
	if a.chart == nil {
		return
	}
	w := a.persistedWindow()
	minutes := chartRange[w]
	if a.chart.selection.rangeMinutes != minutes {
		a.chart.restoreControls(minutes, a.chart.each)
		a.leaderboard.page = 0
		f := &a.flow
		*f = liveFlow{open: f.open, history: f.history, view: f.view, rotation: f.rotation, reading: f.reading}
		a.activityData = activityData{cost: a.activityData.cost, selected: -1, reading: a.activityData.reading}
		a.projectActivityRing()
	}
	if d, ok := parseDigestWindow(w.liveLabel()); ok {
		a.digestWindow = d
	}
}

func (a *boardApp) digestMatches() bool {
	return a.liveWindowLabel() == a.digestWindow.label()
}

func (a *boardApp) persistedWindow() ActivityWindow {
	if pending := a.leaderboard.pending; pending != nil {
		return *pending
	}
	if snapshot := a.snapshot(); snapshot != nil {
		return snapshot.Preferences.LiveWindow
	}
	return ActivityMinute
}
func (a *boardApp) liveWindowChoice() ActivityWindow {
	if a.chart != nil {
		return ActivityWindow(slices.Index(chartRange, a.chart.selection.rangeMinutes))
	}
	return a.persistedWindow()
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
	a.syncChartRange()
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
				defer a.syncChartRange()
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
					a.leaderboard.pending = &requested
					a.changeLiveSetting("board.live_window")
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

func (a *boardApp) openChartEach(anchor tui.Rect) {
	d := newChartDropdown(a.chart, chartFocusEach)
	m := &boardMenu{title: "Time per bar", anchor: &anchor}
	for i, e := range d.entries {
		if e.unavailable != nil {
			continue
		}
		if i == d.selected {
			m.selected = len(m.entries)
			e.label += "  ✓"
		}
		m.entries = append(m.entries, boardMenuEntry{label: e.label, each: d.targets[i].each})
	}
	a.menu = m
}
