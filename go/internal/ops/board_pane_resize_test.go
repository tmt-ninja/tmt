package ops

import (
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestPaneResize(t *testing.T) {
	for _, name := range resizeBoundaries {
		t.Run(name, func(t *testing.T) {
			a := sceneBoard(t, boardLooks()[0].look)
			snap := a.snapshot()
			dir := "down"
			if name == "agents-columns" || name == "digest-columns" {
				dir = "right"
			}
			if err := os.WriteFile(sceneConfigFile(t, a), []byte("[bind]\nr = \"resize-pane "+name+" "+dir+"\"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			conf, err := ReadConfig(snap.ConfigPath)
			if err != nil {
				t.Fatal(err)
			}
			if err := snap.configure(conf); err != nil {
				t.Fatal(err)
			}
			if name == "agents-usage" {
				snap.Preferences.LiveBoardOff = true
			}
			if name == "agents-rows" {
				snap.Preferences.Layout = LayoutStack
			}
			if name == "digest-columns" || name == "digest-rows" {
				a.selectTab(TabActivity)
			}
			draw := func(w uint16) *tui.Buffer { b := tui.EmptyBuffer(tui.NewRect(0, 0, w, 48)); a.renderFrame(b); return b }
			get := func() paneBoundary {
				b := a.resize.find(name)
				if b == nil {
					t.Fatalf("%s missing, have %+v", name, a.resize.frame)
				}
				return *b
			}
			draw(160)
			orig := get()
			a.key(plainKey(tui.CharKey('r')))
			draw(160)
			changed := get()
			if changed.before <= orig.before {
				t.Fatalf("key failed: %+v -> %+v", orig, changed)
			}
			saved := a.controlsNow(nil, nil)
			value := saved.ratios[name]
			mouseDown := tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: changed.hit.X, Row: changed.hit.Y}
			a.mouse(mouseDown)
			draw(62)
			if a.resize.drag != nil {
				t.Fatal("drag survived a terminal resize")
			}
			if changed.columns() {
				a.perform(mustParseAction("resize-pane " + name + " reset"))
				if a.resize.ratios[name] != value {
					t.Fatal("hidden boundary accepted reset")
				}
			}
			draw(160)
			if get().before != changed.before {
				t.Fatal("clamping changed the ratio")
			}
			mouse := func(kind tui.MouseEventKind, b paneBoundary, delta uint16) {
				x, y := b.hit.X, b.hit.Y
				if b.columns() {
					x += delta
				} else {
					y += delta
				}
				a.mouse(tui.MouseEvent{Kind: kind, Button: tui.MouseLeft, Column: x, Row: y})
			}
			mouse(tui.MouseMoved, changed, 0)
			if !bufferContains(draw(160), map[bool]string{true: "↔", false: "↕"}[changed.columns()]) {
				t.Fatal("missing hover")
			}
			mouse(tui.MouseDown, changed, 0)
			mouse(tui.MouseDrag, changed, 2)
			draw(160)
			if get().before != changed.before+2 || a.resize.ratios[name] != value {
				t.Fatalf("drag %+v -> %+v", changed, get())
			}
			mouse(tui.MouseUp, changed, 2)
			draw(160)
			if a.resize.ratios[name] == value || saved.ratios[name] != value {
				t.Fatal("save mutated pending view or failed")
			}
			moved := get()
			for range 2 {
				mouse(tui.MouseDown, moved, 0)
				mouse(tui.MouseUp, moved, 0)
			}
			draw(160)
			if get().before != orig.before || len(a.resize.order) != 0 {
				t.Fatal("double click did not reset")
			}
			a.applyControls(saved)
			draw(160)
			if get().before != changed.before {
				t.Fatal("did not restore")
			}
			a.perform(mustParseAction("resize-pane " + name + " reset"))
			draw(160)
			if get().before != orig.before {
				t.Fatal("reset binding failed")
			}
		})
	}
}
