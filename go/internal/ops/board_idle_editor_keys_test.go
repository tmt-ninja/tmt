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
	return idleRoomTMT(t, app, sceneRoom, "product")
}

func idleRoomTMT(t *testing.T, app *boardApp, room, name string) *Core {
	t.Helper()
	config := sceneConfigFile(t, app)
	return fakeTMT(t, `case "$1 $2" in
"room show") printf '%s\n' '{"room":{"id":"`+room+`","name":"squad-`+name+`","retired":false}}' ;;
config*) printf '%s\n' '{"paths":{"global":"`+strings.TrimSuffix(config, "ops.toml")+`config.toml"}}' ;;
*) exit 9 ;;
esac`)
}

func TestIdleAlertRefreshKeepsOnlyEditedFields(t *testing.T) {
	for _, which := range []string{"renamed", "settings", "replacement"} {
		t.Run(which, func(t *testing.T) {
			app := sceneBoard(t, boardLooks()[0].look)
			app.workspace.Selected = ptr(squadTarget(sceneRoom))
			core := idleTMT(t, app)
			app.openIdleAlert(nil)
			runJobs(t, app, core)
			e := app.idleEditor
			e.after = tui.NewEditor("15m")
			name, room := "product", sceneRoom
			if which == "renamed" {
				name = "design"
			}
			if which == "replacement" {
				room = departWorker
			}
			core = idleRoomTMT(t, app, room, name)
			path := app.snapshot().ConfigPath
			current := "[squad." + name + ".idle_alert]\nenabled = true\nafter = \"1h\"\n"
			if err := os.WriteFile(path, []byte(current), 0600); err != nil {
				t.Fatal(err)
			}
			save := func() {
				screenOf(app, 120, 40)
				pressKey(app, tui.KeyEnter, 0)
				runJobs(t, app, core)
			}
			save()
			raw, err := os.ReadFile(path)
			if err != nil || string(raw) != current || e.notice == nil || e.after.String() != "15m" || e.pending {
				t.Fatalf("unexpected write or lost draft %s %+v", raw, e)
			}
			if which == "replacement" {
				if e.name != "product" || e.enabled || !strings.Contains(*e.notice, "Refused") {
					t.Fatal(*e.notice)
				}
				return
			}
			if e.name != name || !e.enabled || e.focus != 2 || e.choice != 1 || !app.refreshWanted {
				t.Fatalf("missing review %s %v %d %d %s", e.name, e.enabled, e.focus, e.choice, *e.notice)
			}
			app.snapshot().Roster.Squads[0].Name = name
			e.choice = 0
			save()
			raw, err = os.ReadFile(path)
			if err != nil || !strings.Contains(string(raw), `after = "15m"`) || !strings.Contains(string(raw), "enabled = true") || e.unsaved() {
				t.Fatalf("not saved to refreshed scope %s", raw)
			}
		})
	}
}

func TestIdleAlertComparesConcurrentEditsUntilSave(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	app.workspace.Selected = ptr(squadTarget(sceneRoom))
	core := idleTMT(t, app)
	app.openIdleAlert(nil)
	runJobs(t, app, core)
	e := app.idleEditor
	e.enabled = true
	e.after = tui.NewEditor("15m")
	path := app.snapshot().ConfigPath
	current := "[squad.product.idle_alert]\nenabled = true\nafter = \"1h\"\n"
	if err := os.WriteFile(path, []byte(current), 0600); err != nil {
		t.Fatal(err)
	}
	paint := func() string { return screenOf(app, 120, 40) }
	paint()
	pressKey(app, tui.KeyEnter, 0)
	runJobs(t, app, core)
	text := paint()
	if !strings.Contains(text, "After · saved 1h · yours 15m") || !strings.Contains(text, "Alert · saved On · yours On") ||
		!strings.Contains(text, "← choose Save · ⏎ cancel") || e.focus != 2 || e.choice != 1 {
		t.Fatal(text)
	}
	pressKey(app, tui.KeyEnter, 0)
	if e.shown || len(app.jobs) != 0 {
		t.Fatal("Enter did not cancel")
	}
	app.openIdleAlert(nil)
	if !strings.Contains(paint(), "After · saved 1h · yours 15m") {
		t.Fatal("reopen lost the comparison")
	}
	pressKey(app, tui.KeyUp, 0)
	pressKey(app, tui.KeyRight, 0)
	pressKey(app, tui.KeyRight, 0)
	if !strings.Contains(paint(), "After · saved 1h · yours 30m") {
		t.Fatal("comparison did not follow draft")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != current {
		t.Fatal("changed before review", err)
	}
	pressKey(app, tui.KeyEnter, 0)
	runJobs(t, app, core)
	if text := paint(); strings.Contains(text, "· yours") || !strings.Contains(text, "Saved · squad idle alert") {
		t.Fatal(text)
	}
	if raw, err := os.ReadFile(path); err != nil || !strings.Contains(string(raw), `after = "30m"`) {
		t.Fatal("reviewed draft not saved", string(raw), err)
	}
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
