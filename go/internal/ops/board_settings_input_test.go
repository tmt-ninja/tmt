package ops

import (
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestSquadSettingsEditsSavesTogglesAndResetsAnOverride(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	core := keysTMT(t, app)
	name := "product"
	app.openSettingsJob(&name, false)
	runJobs(t, app, core)
	o := app.settings
	if o == nil || o.scope() == nil || *o.scope() != "product" {
		t.Fatalf("settings %+v notice %+v", o, app.notice)
	}
	if selected, _ := o.ui.list.Selected(); selected != "idle_alert.enabled" {
		t.Fatalf("opened on %q", selected)
	}
	// Space flips the selected on/off setting and writes it for the squad.
	app.key(plainKey(tui.CharKey(' ')))
	path := app.snapshot().ConfigPath
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), "[squad.product.idle_alert]") || o.notice == nil || o.notice.message != "Saved to ops.toml" {
		t.Fatalf("ops.toml = %s notice %+v", raw, o.notice)
	}
	if !o.overrides["idle_alert.enabled"] {
		t.Fatal("the written key is an override")
	}
	// r takes the override away again.
	app.key(plainKey(tui.CharKey('r')))
	raw, _ = os.ReadFile(path)
	if strings.Contains(string(raw), "squad.product") || o.notice.message != "Using the all-boards value" {
		t.Fatalf("ops.toml = %s notice %+v", raw, o.notice)
	}
	// Enter edits the value; an invalid draft is refused, Esc keeps the text.
	o.ui.list.Select("idle_alert.after")
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if o.editing == nil || o.editing.name != "idle_alert.after" {
		t.Fatalf("editing %+v", o.editing)
	}
	app.key(plainKey(tui.CharKey('u')))
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if o.editing == nil || o.notice == nil {
		t.Fatalf("an invalid value stays open: %+v %+v", o.editing, o.notice)
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if o.editing != nil || len(o.kept) != 1 {
		t.Fatalf("Esc keeps the text: %+v %v", o.editing, o.kept)
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if o.editing == nil || !o.editKept || !strings.HasSuffix(o.editing.text, "u") {
		t.Fatalf("reopened %+v", o.editing)
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	app.key(plainKey(tui.CharKey('q')))
	if app.settings != nil || !app.refreshWanted {
		t.Fatal("q closes and asks for a read")
	}
}
