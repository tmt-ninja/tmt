package ops

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
	"golang.org/x/text/width"
)

// Only authored labels and ASCII fixture content belong here. User text may
// contain arbitrary glyphs. These structural exceptions follow the Rust guard.
const structuralGlyphs = "─│┌┐└┘├┤┬┴┼━┃┏┓┗┛" + // pane frames and rules
	"▁▂▃▄▅▆▇█▒░■" + // usage bars and legends
	"↩↔↕▣⧉◫" + // replies, dividers and terminal keys
	"·…–—↑↓←→" // separators, truncation, missing data and navigation

func TestBoardLabelGlyphs(t *testing.T) {
	raw, err := os.ReadFile("../../../design/tokens/tokens.json")
	if err != nil {
		t.Fatal(err)
	}
	var tokens struct{ Mark map[string]json.RawMessage }
	if err := json.Unmarshal(raw, &tokens); err != nil {
		t.Fatal(err)
	}
	approved := structuralGlyphs
	for key := range tokens.Mark {
		approved += key
	}
	states := "✎"
	for mark := clistyle.MarkRunning; mark <= clistyle.MarkKeepReply; mark++ {
		states += mark.Symbol()
	}
	valid := func(text string) bool {
		chars := []rune(text)
		for i, r := range chars {
			if strings.ContainsRune(states, r) {
				if i+1 == len(chars) || chars[i+1] != ' ' || (r > unicode.MaxASCII && i > 0 && !unicode.IsSpace(chars[i-1])) {
					return false
				}
			}
			if r <= unicode.MaxASCII || strings.ContainsRune(approved, r) {
				continue
			}
			if r == '\ufe0f' || r == '\u20e3' || width.LookupRune(r).Kind() == width.EastAsianAmbiguous || clistyle.DisplayWidth(string(r)+"\ufe0f") > 1 {
				return false
			}
		}
		return true
	}
	for _, bad := range []string{
		"① squads", "② todos", "③ squads", "⑤ cron", "⏱ cron", "😀 cron", "1️⃣ cron",
		"▶️ Agents", "■️ Claude", "▪️ worker", "↩️ reply", "◐0", "◆✕", "↻lead", "tab✕ 1",
		"◆>row", ">◆ row", "│>◆ row", " >◆ row", "label>◆ row", "—️", "―", "≈️", "≒", "↔️ drag", "⏳ drag",
	} {
		if valid(bad) {
			t.Errorf("accepted %q", bad)
		}
	}
	good := []string{
		"── squads · 0 ──", "▪ worker", "↑ move ↓ · next… –", "Est. ctx avoided 1d: —",
		"◆ 0 ✕ 1 ◐ 2 ● 3 ◌ 4", "2 other", "≡ Checklist · 3 links · 2 todo · 1 done",
		"▁▂▃▄▅▆▇█▒░ ■ Claude · ↩ reply", " │ ◆ row", "↔ drag", "↕ drag", "≈ $",
	}
	for _, r := range states {
		good = append(good, string(r)+" state")
	}
	for _, tab := range allOpsTabs {
		good = append(good, tab.label())
	}
	for _, look := range boardLooks() {
		app := sceneBoard(t, look.look)
		screen := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 36))
		app.renderFrame(screen)
		lines, _ := encodeFrame(screen)
		good = append(good, lines[0], lines[1], lines[len(lines)-1])
	}
	for _, label := range good {
		if !valid(label) {
			t.Errorf("rejected %q", label)
		}
	}
}
