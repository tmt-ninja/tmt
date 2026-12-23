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

func TestAgentsPaletteIsReversibleAndRequiresExplicitSave(t *testing.T) {
	a := sceneBoard(t, studioLook(boardLooks()[0].look))
	core := keysTMT(t, a)
	path := a.snapshot().ConfigPath
	read := func() string {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	before, opening := read(), a.look
	draw := func() { a.renderFrame(tui.EmptyBuffer(tui.NewRect(0, 0, 160, 40))) }
	key := func(c tui.KeyCode) { a.key(plainKey(c)) }
	draw()
	key(tui.CharKey('p'))
	if a.palette == nil || !a.modalOpen() {
		t.Fatal("p did not open Palette")
	}
	pressKey(a, tui.KeyDown, 0)
	draw()
	if a.look == opening {
		t.Fatal("preview missing")
	}
	key(tui.CharKey('e'))
	a.paste("oops;#046688")
	if a.palette.hex != "" {
		t.Fatal("invalid paste accepted")
	}
	a.paste("#149EDD")
	pressKey(a, tui.KeyEnter, 0)
	if a.look.Theme.Ink(clistyle.RoleAccent, a.look.Depth).RGB != 0x149edd {
		t.Fatal("paste was not applied")
	}
	pressKey(a, tui.KeyEsc, 0)
	if a.palette != nil || a.look != opening || before != read() {
		t.Fatal("cancel changed the session or config")
	}
	key(tui.CharKey('p'))
	draw()
	s := a.palette.swatches[1]
	a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: s.X, Row: s.Y})
	if !a.palette.editing || a.palette.tone != 1 {
		t.Fatal("swatch does not edit its own tone")
	}
	a.paste("#DBAAF0")
	pressKey(a, tui.KeyEnter, 0)
	pressKey(a, tui.KeyEnter, 0)
	if before != read() || a.look == opening || a.palette != nil {
		t.Fatal("session apply touched config or lost the preview")
	}
	key(tui.CharKey('p'))
	key(tui.CharKey('e'))
	if !a.palette.editing {
		t.Fatal("can't edit after reopening a custom palette")
	}
	a.paste("73d9ff")
	pressKey(a, tui.KeyEnter, 0)
	key(tui.CharKey('S'))
	runJobs(t, a, core)
	if a.palette.save == nil || before != read() {
		t.Fatal("save needs explicit confirmation")
	}
	pressKey(a, tui.KeyEsc, 0)
	if a.palette == nil || a.palette.save != nil || before != read() {
		t.Fatal("cancelling a save lost the preview or wrote the file")
	}
	key(tui.CharKey('S'))
	runJobs(t, a, core)
	key(tui.CharKey('y'))
	if before != read() {
		t.Fatal("confirmation must queue the write")
	}
	runJobs(t, a, core)
	cfg, err := LoadConfig(core)
	if err != nil {
		t.Fatal(err)
	}
	saved, _, err := cfg.Theme("")
	if err != nil || a.palette != nil || saved != a.look.Theme || saved.Ink(clistyle.RoleReview, a.look.Depth).RGB != 0xdbaaf0 || saved.Ink(clistyle.RoleAccent, a.look.Depth).RGB != 0x73d9ff {
		t.Fatalf("saved palette failed to round trip: %v / %+v", err, a.notice)
	}
}

func TestAgentsColorMixerPreviewAndUndo(t *testing.T) {
	for _, palette := range studioPalettes[1:] {
		if issue := palette.contrastIssue(); issue != "" {
			t.Fatalf("%s %s", palette.name, issue)
		}
	}
	a := sceneBoard(t, studioLook(boardLooks()[0].look))
	initial := a.look
	draw := func() { screenOf(a, 80, 24) }
	a.openPalette()
	draw()
	p := a.palette
	clickAt(a, p.swatches[1]) // its red is not at an end of the slider
	draw()
	r := p.strips[0]
	if r.IsEmpty() {
		t.Fatal("red slider missing")
	}
	for i, x := range []uint16{r.X, r.Right() - 1, r.Right() - 1} {
		a.mouse(tui.MouseEvent{Kind: []tui.MouseEventKind{tui.MouseDown, tui.MouseDrag, tui.MouseUp}[i], Button: tui.MouseLeft, Row: r.Y, Column: x})
		draw()
		if i == 0 && p.mixed()>>16 != 0 {
			t.Fatal("left endpoint")
		}
	}
	if p.mixed()>>16 != 255 || a.look == initial {
		t.Fatal("drag preview")
	}
	pressKey(a, tui.KeyLeft, tui.KeyModShift)
	if p.mixed()>>16 != 239 {
		t.Fatal("shift should move by 16")
	}
	pressKey(a, tui.KeyEsc, 0)
	if a.look != initial || p.editing {
		t.Fatal("undo lost the opening look")
	}
	draw()
	clickAt(a, p.swatches[6])
	a.paste("#182537")
	pressKey(a, tui.KeyEnter, 0)
	if !p.editing || !strings.Contains(p.notice, "contrast") {
		t.Fatal("invisible text accepted")
	}
	pressKey(a, tui.KeyEsc, 0)
	pressKey(a, tui.KeyEsc, 0)
	if a.palette != nil || a.look != initial || len(a.jobs) != 0 {
		t.Fatal("preview should be reversible and local")
	}
}
