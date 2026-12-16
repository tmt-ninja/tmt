package clistyle

import (
	"strings"
	"testing"
)

// tmt-cli-style table/tests.rs. Styling follows measurement, so a reset
// ends before the alignment spaces, even when the next cell ends in m.
func TestTablePaintsContentOnlyAndKeepsActionOnItsRow(t *testing.T) {
	theme, err := ParseTheme("theme", map[string]string{"base": "mono", "working": "reverse", "accent": "bright blue"})
	if err != nil {
		t.Fatal(err)
	}
	table := NewTable(ColumnName, ColumnDetail)
	table.AddAction("retry", Cell{"x", TokenOK}, Cell{Text: "item"})
	table.AddRow(Cell{Text: "long"}, Cell{Text: "data"})
	for _, tc := range []struct {
		depth Depth
		want  string
	}{
		{TrueColor, "  \x1b[7mx\x1b[0m     item  \x1b[94mretry\x1b[0m\n  long  data\n"},
		{NoColor, "  x     item  retry\n  long  data\n"},
	} {
		var out strings.Builder
		if err := table.Write(&out, Terminal{Depth: tc.depth, Theme: &theme}); err != nil || out.String() != tc.want {
			t.Fatalf("%q, %v", out.String(), err)
		}
	}
}

func TestAutoThemePreservesOverridesWithoutMutatingDefault(t *testing.T) {
	theme, err := ParseTheme("theme", map[string]string{"base": "auto", "accent": "#102030"})
	if err != nil {
		t.Fatal(err)
	}
	for _, light := range []bool{true, false} {
		resolved := theme.Resolve(light)
		want := ThemeDark
		if light {
			want = ThemeLight
		}
		if theme.Base != ThemeAuto || resolved.Base != want || resolved.Paint(RoleAccent, TrueColor, "x") != "\x1b[38;2;16;32;48mx\x1b[0m" {
			t.Fatal(theme.Base, resolved.Base)
		}
		if resolved.Resolve(!light).Base != want {
			t.Fatal("explicit theme changed")
		}
	}
}
