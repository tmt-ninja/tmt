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
	// Auto, Side, Stack, then Motion.
	for i := 0; i < 3; i++ {
		app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
		paint()
	}
	if selected, _ := app.help.ui.list.Selected(); selected != "setting-3" {
		t.Fatalf("selected %q", selected)
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if app.help == nil {
		t.Fatal("a value row keeps the panel open")
	}
	config := app.snapshot().ConfigPath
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
