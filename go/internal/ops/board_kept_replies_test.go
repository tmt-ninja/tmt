package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func keptItem(key string, at uint64) keptSummary {
	return keptSummary{key: key, member: "m1", atMS: at, excerpt: "excerpt " + key}
}

func TestKeptSelectionFollowsItsKeyNotItsRow(t *testing.T) {
	var state keptState
	state.clearForSwitch(ptr("m1"))
	state.publish("m1", []keptSummary{keptItem("k2", 200), keptItem("k1", 100)})
	if !state.focus() || *state.selectedKey != "k2" {
		t.Fatal("focus selects the newest")
	}
	state.moveSelection(1)
	state.publish("m1", []keptSummary{keptItem("k3", 300), keptItem("k2", 200), keptItem("k1", 100)})
	if *state.selectedKey != "k1" {
		t.Fatalf("selection %s", *state.selectedKey)
	}
	state.removeConfirmed("m1", "k2")
	if *state.selectedKey != "k1" {
		t.Fatal("removing another keeps the selection")
	}
	state.removeConfirmed("m1", "k1")
	if *state.selectedKey != "k3" {
		t.Fatal("removing the selected one selects its neighbour")
	}
	state.removeConfirmed("m1", "k3")
	if state.focused || state.selectedKey != nil {
		t.Fatal("an empty list drops focus")
	}
}

func TestKPicksARecentReplyAndEnterKeepsItThroughCore(t *testing.T) {
	app := keepCase(t, "kept-reply-keep-picker", boardLooks()[0].look)
	picker := app.kept.picker
	start := picker.selected
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyDown}, Kind: tui.KeyPress})
	if picker.rows[picker.selected].kept {
		t.Fatal("kept rows are skipped")
	}
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyUp}, Kind: tui.KeyPress})
	if picker.selected != start {
		t.Fatal("Up returns")
	}
	app.jobs = nil
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEnter}, Kind: tui.KeyPress})
	if len(app.jobs) != 1 || app.jobs[0].progress != "Keeping reply…" {
		t.Fatalf("Enter keeps: %+v", app.jobs)
	}
	app.key(tui.KeyEvent{Code: tui.KeyCode{Kind: tui.KeyEsc}, Kind: tui.KeyPress})
	if app.kept.picker != nil {
		t.Fatal("Esc closes the picker")
	}
}

func TestOldCoreSentRefusalPreservesAnswerPicker(t *testing.T) {
	a := keepCase(t, "kept-reply-keep-hover", boardLooks()[0].look)
	a.finishedKeptAdd(sceneMember, "msg_req_12345678-1111-4111-8111-111111111111", nil, newError("API_INPUT_INVALID", "unsupported key"))
	if a.notice == nil || !a.notice.failed || !a.keepMessageCapable() {
		t.Fatal("older Core should refuse only the sent pin")
	}
	a.key(tui.KeyEvent{Code: tui.CharKey('K'), Modifiers: tui.KeyModShift, Kind: tui.KeyPress})
	if a.kept.picker == nil {
		t.Fatal("lost existing answer picker")
	}
}
