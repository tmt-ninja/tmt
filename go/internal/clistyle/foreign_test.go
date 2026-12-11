package clistyle

import (
	"reflect"
	"strings"
	"testing"
)

func flatForeign(rows [][]ForeignRun) []string {
	out := []string{}
	for _, row := range rows {
		var text strings.Builder
		for _, run := range row {
			text.WriteString(run.Text)
		}
		out = append(out, text.String())
	}
	return out
}

func attrsOf(row []ForeignRun) []ForeignAttr {
	var attrs []ForeignAttr
	for _, run := range row {
		attrs = append(attrs, run.Attr)
	}
	return attrs
}

func shadePtr(s Shade) *Shade { return &s }

func TestForeignColoursAndAttributesSplitARowIntoRuns(t *testing.T) {
	rows := ParseForeign("\x1b[31mred\x1b[39m plain \x1b[1;4mbold\x1b[0m")
	if got := flatForeign(rows); !reflect.DeepEqual(got, []string{"red plain bold"}) {
		t.Fatal(got)
	}
	attrs := attrsOf(rows[0])
	if !reflect.DeepEqual(attrs[0].Fg, shadePtr(IndexedShade(1))) || !reflect.DeepEqual(attrs[1], ForeignAttr{}) || !attrs[2].Bold || !attrs[2].Underline {
		t.Fatalf("%+v", attrs)
	}
}

func TestForeignExtendedColoursInBothForms(t *testing.T) {
	attrs := attrsOf(ParseForeign("\x1b[38;5;208ma\x1b[48;2;1;2;3mb\x1b[38:2::9:8:7mc\x1b[48:5:21md")[0])
	if !reflect.DeepEqual(attrs[0].Fg, shadePtr(IndexedShade(208))) || !reflect.DeepEqual(attrs[1].Bg, shadePtr(RGBShade(1, 2, 3))) ||
		!reflect.DeepEqual(attrs[2].Fg, shadePtr(RGBShade(9, 8, 7))) || !reflect.DeepEqual(attrs[3].Bg, shadePtr(IndexedShade(21))) {
		t.Fatalf("%+v", attrs)
	}
	// Truncated or out-of-range colours leave the attribute alone.
	rows := ParseForeign("\x1b[38;5;999mx\x1b[38;2;1mY\x1b[38;5m")
	if got := flatForeign(rows); !reflect.DeepEqual(got, []string{"xY"}) {
		t.Fatal(got)
	}
	for _, run := range rows[0] {
		if !reflect.DeepEqual(run.Attr, ForeignAttr{}) {
			t.Fatalf("%+v", run)
		}
	}
}

func TestForeignTheColonFormIsReadByPositionWithOrWithoutAColourSpace(t *testing.T) {
	attrs := attrsOf(ParseForeign("\x1b[38:2:0:10:20:30ma\x1b[38:2::11:21:31mb\x1b[38:2:12:22:32mc\x1b[48:2:7:1:2:3md")[0])
	want := []*Shade{shadePtr(RGBShade(10, 20, 30)), shadePtr(RGBShade(11, 21, 31)), shadePtr(RGBShade(12, 22, 32))}
	for index, shade := range want {
		if !reflect.DeepEqual(attrs[index].Fg, shade) {
			t.Fatalf("%d: %+v", index, attrs[index])
		}
	}
	if !reflect.DeepEqual(attrs[3].Bg, shadePtr(RGBShade(1, 2, 3))) {
		t.Fatalf("%+v", attrs[3])
	}
}

func TestForeignEveryOtherEscapeIsDroppedAndNoneReachesTheText(t *testing.T) {
	hostile := "a\x1b[2J\x1b[H\x1b[31;999Hb\x1b]0;title\x07c\x1b]52;c;AAAA\x1b\\d" +
		"\x1bPq data\x1b\\e\x1b(0f\x1b7g\x1b=h\r\x08\x07i\u009b31mj"
	rows := ParseForeign(hostile)
	if got := flatForeign(rows); !reflect.DeepEqual(got, []string{"abcdefghij"}) {
		t.Fatal(got)
	}
	last := rows[0][len(rows[0])-1]
	for _, run := range rows[0][:len(rows[0])-1] {
		if !reflect.DeepEqual(run.Attr, ForeignAttr{}) {
			t.Fatalf("%+v", run)
		}
	}
	if last.Text != "j" || !reflect.DeepEqual(last.Attr.Fg, shadePtr(IndexedShade(1))) {
		t.Fatalf("%+v", last)
	}
}

func TestForeignNewlinesMakeRowsTabsBecomeASpaceAndAnUnfinishedEscapeEndsQuietly(t *testing.T) {
	for text, want := range map[string][]string{
		"one\ntwo\n\nfour": {"one", "two", "", "four"}, "a\tb": {"a b"}, "ok\x1b[31": {"ok"}, "ok\x1b": {"ok"}, "": {},
	} {
		if got := flatForeign(ParseForeign(text)); !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: %q", text, got)
		}
	}
}

func TestForeignAResetClearsEverythingAndAnEmptySGRIsAReset(t *testing.T) {
	attrs := attrsOf(ParseForeign("\x1b[1;31mA\x1b[mB\x1b[7mC\x1b[27mD")[0])
	if !attrs[0].Bold || !reflect.DeepEqual(attrs[1], ForeignAttr{}) || !attrs[2].Reverse || attrs[3].Reverse {
		t.Fatalf("%+v", attrs)
	}
}

func TestForeignWidthCountsCellsNotCharacters(t *testing.T) {
	if got := ForeignWidth(ParseForeign("界a​b")[0]); got != 4 {
		t.Fatal(got)
	}
}
