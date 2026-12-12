package ops

import (
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// idleTMT answers the squad's room and the config paths of the scene.
func idleTMT(t *testing.T, app *boardApp) *Core {
	t.Helper()
	config := app.snapshot().ConfigPath
	return fakeTMT(t, `case "$1 $2" in
"room show") printf '%s\n' '{"room":{"id":"`+sceneRoom+`","name":"squad-product","retired":false}}' ;;
config*) printf '%s\n' '{"paths":{"global":"`+strings.TrimSuffix(config, "ops.toml")+`config.toml"}}' ;;
*) exit 9 ;;
esac`)
}

func TestIdleAlertOpensOnTheSquadLoadsChoosesAPresetAndSaves(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	selected := squadTarget(sceneRoom)
	app.workspace.Selected = &selected
	core := idleTMT(t, app)
	app.workspaceAction("IdleAlert")
	if app.idleEditor == nil || !app.idleEditor.pending {
		t.Fatalf("editor %+v notice %+v", app.idleEditor, app.notice)
	}
	runJobs(t, app, core)
	e := app.idleEditor
	if e.pending || e.config == nil || e.notice != nil {
		t.Fatalf("loaded %+v", e)
	}
	paint := func() { app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 120, 40))) }
	paint()
	// Down to After, Right to the first preset, Down to Save, Enter.
	for _, code := range []tui.KeyCode{{Kind: tui.KeyDown}, {Kind: tui.KeyRight}, {Kind: tui.KeyDown}, {Kind: tui.KeyEnter}} {
		app.key(plainKey(code))
		paint()
	}
	if e.after.String() != "15m" || !e.pending {
		t.Fatalf("after %q pending %v notice %v", e.after.String(), e.pending, e.notice)
	}
	runJobs(t, app, core)
	raw, _ := os.ReadFile(app.snapshot().ConfigPath)
	if !strings.Contains(string(raw), `after = "15m"`) || e.notice == nil || *e.notice != "✓ Saved · squad idle alert" || !app.refreshWanted {
		t.Fatalf("ops.toml = %s; notice %v", raw, e.notice)
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if app.idleEditor != nil {
		t.Fatal("Esc closes a saved editor")
	}
}

func TestAnUnsavedIdleDraftHidesAndReopensWithDiscard(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	selected := squadTarget(sceneRoom)
	app.workspace.Selected = &selected
	core := idleTMT(t, app)
	app.openIdleAlert(nil)
	runJobs(t, app, core)
	e := app.idleEditor
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 120, 40)))
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyRight})) // toggles Alert
	app.paste("ignored on the Alert row")
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
	app.paste("4")
	if !e.unsaved() || !strings.HasSuffix(e.after.String(), "4") {
		t.Fatalf("draft after %q", e.after.String())
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if app.idleEditor != e || e.shown {
		t.Fatal("Esc hides an unsaved draft")
	}
	app.openIdleAlert(nil)
	if !e.shown || !e.reopened || e.buttons() != 3 {
		t.Fatalf("reopened %+v", e)
	}
	app.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 120, 40)))
	var discard *tui.Rect
	for _, hit := range e.hits {
		if hit.control.kind == idleControlDiscard {
			area := hit.area
			discard = &area
		}
	}
	if discard == nil {
		t.Fatal("Discard is painted")
	}
	app.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: discard.X, Row: discard.Y})
	if app.idleEditor != nil {
		t.Fatal("Discard drops the draft")
	}
}
