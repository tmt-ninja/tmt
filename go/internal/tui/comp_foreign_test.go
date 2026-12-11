package tui

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

func TestForeignColoursFollowTheTerminalDepthAndAttributesAlwaysStay(t *testing.T) {
	fg, bg := clistyle.RGBShade(250, 10, 10), clistyle.IndexedShade(21)
	attr := clistyle.ForeignAttr{Fg: &fg, Bg: &bg, Bold: true, Reverse: true}
	trueColor := ForeignStyle(attr, clistyle.TrueColor)
	if !trueColor.HasFg || trueColor.Fg != RGBColor(250, 10, 10) || !trueColor.HasBg || trueColor.Bg != IndexedColor(21) {
		t.Fatalf("true colour: %+v", trueColor)
	}
	sixteen := ForeignStyle(attr, clistyle.ANSI16)
	if sixteen.Fg != IndexedColor(9) || sixteen.Bg != IndexedColor(4) {
		t.Fatalf("ansi16: %+v", sixteen)
	}
	none := ForeignStyle(attr, clistyle.NoColor)
	if none.HasFg || none.HasBg {
		t.Fatalf("no colour: %+v", none)
	}
	for _, style := range []Style{trueColor, sixteen, none} {
		if style.AddModifier&(ModifierBold|ModifierReversed) != ModifierBold|ModifierReversed {
			t.Fatalf("attributes dropped: %+v", style)
		}
	}
}
