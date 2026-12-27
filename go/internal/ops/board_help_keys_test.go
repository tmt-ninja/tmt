package ops

import (
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestQuestionMarkOpensHelpAndChoosingMotionSavesItOnTheLane(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	paint := func() { app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 48))) }
	app.key(plainKey(tui.CharKey('?')))
	if app.help == nil {
		t.Fatal("? opens Help")
	}
	paint()
	// Reading: ↓ scrolls to the end of the keys, then reaches the settings rows.
	for i := 0; i < 400 && !app.help.settings; i++ {
		app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
		paint()
	}
	if !app.help.settings {
		t.Fatal("↓ past the keys reaches the settings rows")
	}
	// Motion follows TMT settings and the layout choice.
	for range 2 {
		app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
		paint()
	}
	if selected, _ := app.help.choices.list.Selected(); selected != "motion" {
		t.Fatalf("selected %q", selected)
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if app.help == nil {
		t.Fatal("a value row keeps the panel open")
	}
	config := sceneConfigFile(t, app)
	core := fakeTMT(t, `case "$1" in
config) printf '%s\n' '{"paths":{"global":"`+strings.TrimSuffix(config, "ops.toml")+`config.toml"}}' ;;
*) exit 9 ;;
esac`)
	if progress := runJobs(t, app, core); len(progress) != 1 {
		t.Fatalf("jobs = %q", progress)
	}
	raw, _ := os.ReadFile(config)
	if !strings.Contains(string(raw), "motion = false") || !app.snapshot().Preferences.MotionOff {
		t.Fatalf("ops.toml = %s; notice %+v", raw, app.notice)
	}
	app.key(plainKey(tui.CharKey('q')))
	if app.help != nil {
		t.Fatal("q closes Help")
	}
}

func TestWorkspaceSettingsPreviewAndSetupReturn(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.driver = "tmux"
	core := keysTMT(t, a)
	a.driverKeys = &KeyObservation{Driver: KeyTmux}
	before, err := os.ReadFile(a.snapshot().ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	opening := a.look
	paint := func() *tui.Buffer {
		b := tui.EmptyBuffer(tui.NewRect(0, 0, 100, 36))
		a.renderFrame(b)
		return b
	}
	typeText(a, ",")
	paint()
	for _, entry := range []string{"theme", "terminal", "bindings"} {
		a.help.choices.list.Select(entry)
		if selected, _ := a.help.choices.list.Selected(); selected != entry {
			t.Fatal(entry)
		}
		paint()
		pressKey(a, tui.KeyEnter, 0)
		runJobs(t, a, core)
		switch entry {
		case "theme":
			if a.themePicker == nil || bufferContains(paint(), "Tab help") {
				t.Fatal("workspace menu obscured theme preview")
			}
			pressKey(a, tui.KeyEnd, 0)
			if themeBaseName(a.look.Theme) != "mono" || a.look == opening {
				t.Fatal("theme did not preview")
			}
		case "terminal":
			if a.terminalKeys == nil || !a.terminalKeys.guide || bufferContains(paint(), "Tab help") {
				t.Fatal("terminal setup did not open above settings")
			}
		case "bindings":
			if b := paint(); a.settings == nil || a.settings.host == nil || !bufferContains(b, "Bindings") || bufferContains(b, "Tab help") {
				t.Fatal("bindings did not open")
			}
		}
		pressKey(a, tui.KeyEsc, 0)
		if !bufferContains(paint(), "Tab help") || a.look != opening || a.settings != nil || a.terminalKeys != nil || a.themePicker != nil {
			t.Fatalf("%s: did not return to workspace settings", entry)
		}
		if id, _ := a.help.choices.list.Selected(); id != entry {
			t.Fatalf("%s: returned on %s", entry, id)
		}
	}
	if after, err := os.ReadFile(a.snapshot().ConfigPath); err != nil || string(after) != string(before) {
		t.Fatal("preview or cancellation wrote the configuration")
	}
}

func TestWorkspaceSettingsWalk(t *testing.T) {
	for _, width := range []uint16{160, 100, 80, 60, 44} {
		app := sceneBoard(t, boardLooks()[0].look)
		app.driverKeys = &KeyObservation{Driver: KeyTmux, ReturnKey: ptr("M-g")}
		typeText(app, ",")
		h := app.help
		paint := func(height uint16) *tui.Buffer {
			t.Helper()
			b := tui.EmptyBuffer(tui.NewRect(0, 0, width, height))
			app.renderFrame(b)
			if app.help != h || !h.settings || h.choices.frame == nil || h.choices.frame.List == nil {
				t.Fatalf("%d: lost settings", width)
			}
			id, _ := h.choices.list.Selected()
			for _, r := range h.choices.frame.List.Geometry {
				if r.ID == id && !r.Visible.IsEmpty() {
					return b
				}
			}
			t.Fatalf("%dx%d: selection %q not visible", width, height, id)
			return nil
		}
		if b := paint(36); !bufferContains(b, "› TMT settings") || !bufferContains(b, "Squad settings") || !bufferContains(b, "Tab help") || bufferContains(b, "Token window") {
			t.Fatalf("%d: unclear settings", width)
		}
		for i, entry := range app.workspaceSettingEntries() {
			if i > 0 {
				pressKey(app, tui.KeyDown, 0)
			}
			paint(14)
			if id, _ := h.choices.list.Selected(); id != entry.id {
				t.Fatalf("%d: got %q, want %q", width, id, entry.id)
			}
		}
		pressKey(app, tui.KeyDown, 0)
		paint(36)
		if id, _ := h.choices.list.Selected(); id != "squad:"+sceneRoom {
			t.Fatalf("%d: passed last row", width)
		}
		pressKey(app, tui.KeyTab, 0)
		drawSized(app, width, 36)
		if h.settings || h.ui.frame == nil {
			t.Fatal("Tab did not show Help")
		}
		pressKey(app, tui.KeyBackTab, tui.KeyModShift)
		paint(36)
		for _, hit := range h.choices.frame.List.Geometry {
			if hit.ID == "range" {
				app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: hit.Visible.X + 1, Row: hit.Visible.Y})
				break
			}
		}
		if app.menu == nil || app.menu.title != liveWindowMenu {
			t.Fatal("click did not open Range")
		}
		pressKey(app, tui.KeyEsc, 0)
		paint(36)
		pressKey(app, tui.KeyEsc, 0)
		typeText(app, ",")
		h = app.help
		paint(36)
		if id, _ := h.choices.list.Selected(); id != "range" || len(app.jobs) != 0 {
			t.Fatalf("%d: returned to %q with %d writes", width, id, len(app.jobs))
		}
		pressKey(app, tui.KeyHome, 0)
		pressKey(app, tui.KeyDown, 0)
		paint(36)
		pressKey(app, tui.KeyEnter, 0)
		if app.menu == nil || app.menu.title != "Layout" || len(app.menu.entries) != 3 {
			t.Fatal("missing layout choices")
		}
		b := tui.EmptyBuffer(tui.NewRect(0, 0, width, 36))
		app.renderFrame(b)
		if !bufferContains(b, "Fit the terminal") || bufferContains(b, "Tab help") {
			t.Fatalf("%d: layout choices must own the only settings footer", width)
		}
		pressKey(app, tui.KeyEsc, 0)
		paint(36)
		app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: 0, Row: 0})
		if app.help != nil || len(app.jobs) != 0 {
			t.Fatal("outside press should only dismiss Settings")
		}
	}
}
