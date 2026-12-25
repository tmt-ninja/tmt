package clistyle

import "testing"

// Native glyphs.rs::the_first_set_locale_decides_and_only_utf_8_keeps_unicode.
func TestFirstSetLocaleDecidesAndOnlyUTF8KeepsUnicode(t *testing.T) {
	for _, c := range []struct {
		lcAll, lcCtype, lang string
		want                 Glyphs
	}{
		{"", "", "", GlyphsUnicode},
		{"", "", "en_US.UTF-8", GlyphsUnicode},
		{"", "", "C.utf8", GlyphsUnicode},
		{"", "", "de_DE.UTF-8@euro", GlyphsUnicode},
		{"", "UTF-8", "", GlyphsUnicode},
		{"", "", "utf8", GlyphsUnicode},
		{"UTF-8@euro", "", "", GlyphsUnicode},
		{"", "", "C", GlyphsASCII},
		{"", "", "ISO-8859-1", GlyphsASCII},
		{"", "", "POSIX", GlyphsASCII},
		{"", "", "en_US", GlyphsASCII},
		{"", "", "en_US.ISO-8859-1", GlyphsASCII},
		{"C", "", "en_US.UTF-8", GlyphsASCII},
		{"", "C", "en_US.UTF-8", GlyphsASCII},
		{"", "en_US.UTF-8", "C", GlyphsUnicode},
		{"en_US.UTF-8", "C", "C", GlyphsUnicode},
	} {
		if got := GlyphsFromLocale(c.lcAll, c.lcCtype, c.lang); got != c.want {
			t.Errorf("%q %q %q = %d, want %d", c.lcAll, c.lcCtype, c.lang, got, c.want)
		}
	}
}

// Native mark.rs::every_mark_has_its_own_symbol and
// every_mark_has_its_own_single_ascii_character.
func TestEveryMarkHasItsOwnSymbolAndASCIICharacter(t *testing.T) {
	wantSymbols := []string{"●", "○", "◌", "↻", "✓", "✕", "!", "◆", "◐", "▪", "⚑", "■"}
	wantASCII := []string{"*", "o", ".", "@", "+", "x", "!", "#", "%", "$", "&", "="}
	if len(marks) != len(wantSymbols) {
		t.Fatalf("%d marks", len(marks))
	}
	symbols, ascii := map[string]bool{}, map[string]bool{}
	for i := range marks {
		mark := Mark(i)
		if mark.Symbol() != wantSymbols[i] || mark.ASCII() != wantASCII[i] {
			t.Errorf("mark %d = %q %q", i, mark.Symbol(), mark.ASCII())
		}
		form := mark.ASCII()
		if len(form) != 1 || form[0] <= ' ' || form[0] > '~' {
			t.Errorf("mark %d ASCII form %q", i, form)
		}
		for j := range marks {
			if j != i && Mark(j).Symbol() == form {
				t.Errorf("mark %d ASCII form is mark %d's symbol", i, j)
			}
		}
		if mark.Glyph(GlyphsUnicode) != mark.Symbol() || mark.Glyph(GlyphsASCII) != form {
			t.Errorf("mark %d glyphs", i)
		}
		symbols[mark.Symbol()], ascii[form] = true, true
	}
	if len(symbols) != len(marks) || len(ascii) != len(marks) {
		t.Error("marks share a form")
	}
}
