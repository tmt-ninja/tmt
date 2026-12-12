package ops

import (
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestThemePickerPreviewsCancelsAndSavesTheChosenBase(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	core := keysTMT(t, app)
	opening := app.look
	app.perform(mustParseAction("theme"))
	runJobs(t, app, core)
	p := app.themePicker
	if p == nil || p.selected() == "" {
		t.Fatalf("picker %+v notice %+v", p, app.notice)
	}
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 120, 40)))
	for p.selected() != "mono" {
		app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
	}
	if app.look.Theme.Base != clistyle.ThemeMono {
		t.Fatalf("preview base %v", app.look.Theme.Base)
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if app.themePicker != nil || app.look != opening {
		t.Fatal("Esc restores the opening look")
	}
	app.perform(mustParseAction("theme"))
	runJobs(t, app, core)
	for app.themePicker.selected() != "mono" {
		app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	raw, _ := os.ReadFile(app.snapshot().ConfigPath)
	if app.themePicker != nil || !strings.Contains(string(raw), "base = \"mono\"") || app.notice == nil || app.notice.text != "Set theme mono for all boards (board only)" {
		t.Fatalf("ops.toml = %s notice %+v", raw, app.notice)
	}
}
