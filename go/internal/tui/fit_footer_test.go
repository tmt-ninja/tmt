package tui

import "testing"

func TestFitFooterDropsTheWayBackLast(t *testing.T) {
	const text = "↑↓ scroll · PgUp/PgDn page · Tab settings · Esc close"
	for width, want := range map[int]string{
		80: text,
		40: "↑↓ scroll · PgUp/PgDn page · Esc close",
		30: "↑↓ scroll · Esc close",
		12: "Esc close",
		3:  "Esc close",
	} {
		if got := FitFooter(text, " · ", width); got != want {
			t.Errorf("FitFooter(%d) = %q, want %q", width, got, want)
		}
	}
	if got := FitFooter("Esc back · ↑↓ choose", " · ", 10); got != "Esc back" {
		t.Errorf("leading way back = %q", got)
	}
}
