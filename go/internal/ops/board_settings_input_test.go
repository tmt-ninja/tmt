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
	paint := func() *tui.Buffer {
		b := tui.EmptyBuffer(tui.NewRect(0, 0, 60, 24))
		app.renderFrame(b)
		return b
	}
	if b := paint(); !bufferContains(b, "Enter save") || !bufferContains(b, "product") {
		t.Fatal("valid draft must show its target and save action")
	}
	app.key(plainKey(tui.CharKey('u')))
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if o.editing == nil || o.notice == nil {
		t.Fatalf("an invalid value stays open: %+v %+v", o.editing, o.notice)
	}
	if b := paint(); !bufferContains(b, "5m-24h") || bufferContains(b, "Enter save") || bufferContains(b, "✓ valid") {
		t.Fatal("invalid draft must explain the allowed range instead of offering save")
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(raw) {
		t.Fatal("invalid preview changed ops.toml")
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if o.editing != nil || len(o.kept) != 1 {
		t.Fatalf("Esc keeps the text: %+v %v", o.editing, o.kept)
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if o.editing == nil || !o.editKept || !strings.HasSuffix(o.editing.input.String(), "u") {
		t.Fatalf("reopened %+v", o.editing)
	}
	app.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	app.key(plainKey(tui.CharKey('q')))
	if app.settings != nil || !app.refreshWanted {
		t.Fatal("q closes and asks for a read")
	}
}

func TestBindingsFindOnlyNamesAndPresets(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	core := keysTMT(t, a)
	a.driver = "tmux"
	a.openSettingsJob(nil, true)
	runJobs(t, a, core)
	o := a.settings
	if o == nil || o.host == nil || o.host.quick {
		t.Fatal("missing full binding list")
	}
	paint := func() *tui.Buffer {
		b := tui.EmptyBuffer(tui.NewRect(0, 0, 60, 24))
		a.renderFrame(b)
		return b
	}
	if !bufferContains(paint(), "/ find") {
		t.Fatal("missing binding search shortcut")
	}
	o.entry("bind.z").Description = "private-preview"
	typeText(a, "/private-preview")
	if a.menu == nil || len(a.menu.entries) != 1 || a.menu.entries[0].kind != choiceInfo || !bufferContains(paint(), "No match") {
		t.Fatal("binding search included preview data")
	}
	pressKey(a, tui.KeyEsc, 0)
	typeText(a, "/bind.z")
	if !bufferContains(paint(), "Find binding") {
		t.Fatal("missing search heading")
	}
	pressKey(a, tui.KeyEnter, 0)
	if a.menu != nil || o.selectedKey() != "bind.z" || o.editing != nil || len(a.jobs) > 0 {
		t.Fatal("search should select the key without opening or running it")
	}
	typeText(a, "/custom command")
	pressKey(a, tui.KeyEnter, 0)
	if pick := o.selectedPick(); pick == nil || pick.id != "host-custom" {
		t.Fatal("preset search missed custom command")
	}
	pressKey(a, tui.KeyEnter, 0)
	typeText(a, "/")
	if a.menu != nil || o.editing == nil || !strings.Contains(o.editing.input.String(), "/") {
		t.Fatal("search intercepted ordinary input")
	}
}

func TestBindingPasteOnlyEditsFocusedCommand(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	core := keysTMT(t, a)
	a.driver = "tmux"
	a.loadSettingsJob(nil, true, true)
	runJobs(t, a, core)
	o := a.settings
	o.ui.list.Select("pick:host-right")
	pressKey(a, tui.KeyEnter, 0)
	a.paste("left")
	if o.editing == nil || o.editing.input.String() != "swap right" {
		t.Fatal("paste changed a read-only preset")
	}
	pressKey(a, tui.KeyEsc, 0)
	o.ui.list.Select("pick:host-custom")
	pressKey(a, tui.KeyEnter, 0)
	a.key(tui.KeyEvent{Code: tui.CharKey('u'), Modifiers: tui.KeyModControl})
	a.paste("swap left")
	if o.editing == nil || o.editing.input.String() != "swap left" || o.draft == nil {
		t.Fatal("custom command did not preview pasted text")
	}
	pressKey(a, tui.KeyTab, 0)
	a.paste("right")
	if !o.bindingScope || o.editing.input.String() != "swap left" {
		t.Fatal("scope consumed text intended for the command")
	}
	pressKey(a, tui.KeyEsc, 0)
	if o.editing != nil || len(a.jobs) > 0 {
		t.Fatal("cancel did not return to the presets")
	}
}

func TestSquadSettingsActionsReturnToWorkspace(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	core := keysTMT(t, a)
	typeText(a, ",")
	pressKey(a, tui.KeyEnd, 0)
	pressKey(a, tui.KeyEnter, 0)
	runJobs(t, a, core)
	if a.settings == nil || !a.settings.fromMenu {
		t.Fatal("fast navigation before first paint missed squad settings")
	}
	pressKey(a, tui.KeyHome, 0)
	pressKey(a, tui.KeyEnter, 0)
	b := tui.EmptyBuffer(tui.NewRect(0, 0, 100, 36))
	a.renderFrame(b)
	if a.menu == nil || a.settings != nil || !bufferContains(b, "Checklist") {
		t.Fatal("squad Actions row did not open the action menu")
	}
	pressKey(a, tui.KeyEsc, 0)
	a.renderFrame(b)
	if a.menu != nil || a.help == nil || !bufferContains(b, "› Squad settings") {
		t.Fatal("actions lost the calling workspace row")
	}
}

func TestSquadSettingsPasteValidatesBeforeSaving(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	core := keysTMT(t, a)
	a.openSettingsJob(ptr("product"), false)
	runJobs(t, a, core)
	o := a.settings
	o.ui.list.Select("idle_alert.after")
	pressKey(a, tui.KeyEnter, 0)
	a.key(tui.KeyEvent{Code: tui.CharKey('u'), Modifiers: tui.KeyModControl})
	a.paste("15m\n")
	if o.editing.input.String() != "" || o.draft != nil {
		t.Fatal("accepted a multi-line paste in a single value")
	}
	a.paste("2m")
	if o.editing.input.String() != "2m" || o.draft != nil || o.notice == nil {
		t.Fatal("pasted value skipped validation")
	}
	pressKey(a, tui.KeyHome, 0)
	a.paste("1")
	if o.editing.input.String() != "12m" || o.draft == nil || o.notice != nil {
		t.Fatal("paste did not insert at the caret and validate")
	}
	pressKey(a, tui.KeyEnter, 0)
	raw, err := os.ReadFile(a.snapshot().ConfigPath)
	if err != nil || o.editing != nil || !strings.Contains(string(raw), "[squad.product.idle_alert]") || !strings.Contains(string(raw), "12m") {
		t.Fatalf("saved settings: %s (%v)", raw, err)
	}
}

func TestSquadSettingsStaleDraftKeepsNewerFile(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	core := keysTMT(t, a)
	a.openSettingsJob(ptr("product"), false)
	runJobs(t, a, core)
	o := a.settings
	o.ui.list.Select("idle_alert.after")
	pressKey(a, tui.KeyEnter, 0)
	a.key(tui.KeyEvent{Code: tui.CharKey('u'), Modifiers: tui.KeyModControl})
	typeText(a, "15m")
	if o.draft == nil || o.editing.input.String() != "15m" {
		t.Fatal("valid draft should be ready for save")
	}
	path := a.snapshot().ConfigPath
	const newer = "[squad.product.idle_alert]\nafter = '45m'\n"
	if err := os.WriteFile(path, []byte(newer), 0600); err != nil {
		t.Fatal(err)
	}
	pressKey(a, tui.KeyEnter, 0)
	b := tui.EmptyBuffer(tui.NewRect(0, 0, 60, 24))
	a.renderFrame(b)
	if !bufferContains(b, "Reopen settings") || !bufferContains(b, "15m") || bufferContains(b, "Enter save") {
		t.Fatal("conflicting save must explain recovery and retain the draft")
	}
	pressKey(a, tui.KeyEnter, 0)
	if raw, err := os.ReadFile(path); err != nil || string(raw) != newer {
		t.Fatalf("newer file changed: %s (%v)", raw, err)
	}
}

func TestSquadSettingsFindAndScope(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	core := keysTMT(t, a)
	a.openSettingsJob(ptr("product"), false)
	runJobs(t, a, core)
	o := a.settings
	paint := func() *tui.Buffer {
		b := tui.EmptyBuffer(tui.NewRect(0, 0, 60, 24))
		a.renderFrame(b)
		return b
	}
	if b := paint(); !bufferContains(b, "/ find") || !bufferContains(b, "Squad product · idle_alert.enabled") || !bufferContains(b, "Esc close") {
		t.Fatal("missing scope or navigation")
	}
	o.ui.list.Select("rows")
	if b := paint(); bufferContains(b, "{\"columns\"") || !bufferContains(b, "8 columns") || !bufferContains(b, "team preset") || bufferContains(b, "default:") || !bufferContains(b, "config show --squad product") {
		t.Fatal("squad list should summarize the grid and show the source without duplicating its value")
	}
	typeText(a, "/idle alert after")
	if b := paint(); !bufferContains(b, "Find setting") || bufferContains(b, "/ find") || a.menu == nil || len(a.menu.entries) != 1 || a.menu.entries[0].id != "idle_alert.after" {
		t.Fatal("find did not narrow by name")
	}
	pressKey(a, tui.KeyEnter, 0)
	if b := paint(); a.menu != nil || o.editing != nil || !bufferContains(b, "Squad product · idle_alert.after") {
		t.Fatal("find should select, not edit")
	}
	typeText(a, "/missing-field")
	if !bufferContains(paint(), "No match") {
		t.Fatal("missing no-match feedback")
	}
	pressKey(a, tui.KeyEnter, 0)
	if a.menu == nil {
		t.Fatal("empty search submitted")
	}
	pressKey(a, tui.KeyEsc, 0)
	if o.selectedKey() != "idle_alert.after" {
		t.Fatal("cancel lost selection")
	}
	typeText(a, "/")
	a.paste("board.startup_tab")
	pressKey(a, tui.KeyEnter, 0)
	if b := paint(); !bufferContains(b, "Read only · board.startup_tab") || bufferContains(b, "Enter edit") {
		t.Fatal("read-only row offered edit")
	}
	typeText(a, "/keys.member-checklist")
	pressKey(a, tui.KeyEnter, 0)
	if b := paint(); !bufferContains(b, "All boards · keys.member-checklist") {
		t.Fatal("global rebind presented as squad-only")
	}
	if a.settings != o || o.editing != nil || len(a.jobs) != 0 {
		t.Fatal("finding a row must not start an operation")
	}
}
