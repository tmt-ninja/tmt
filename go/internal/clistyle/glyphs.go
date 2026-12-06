package clistyle

import (
	"os"
	"strings"
	"sync"
)

// Glyphs is native tmt-cli-style glyphs.rs: whether marks draw as Unicode or ASCII.
type Glyphs uint8

const (
	GlyphsUnicode Glyphs = iota
	GlyphsASCII
)

// GlyphsFromLocale picks ASCII when the first set of LC_ALL, LC_CTYPE and LANG names a
// charset other than UTF-8, including C and POSIX; an unset locale stays Unicode.
func GlyphsFromLocale(lcAll, lcCtype, lang string) Glyphs {
	locale := ""
	for _, value := range []string{lcAll, lcCtype, lang} {
		if value != "" {
			locale = value
			break
		}
	}
	if locale == "" {
		return GlyphsUnicode
	}
	base, _, _ := strings.Cut(locale, "@")
	charset := base
	if i := strings.LastIndex(base, "."); i >= 0 {
		charset = base[i+1:]
	}
	switch strings.ToLower(charset) {
	case "utf-8", "utf8":
		return GlyphsUnicode
	}
	return GlyphsASCII
}

// GlyphsFromEnv reads the locale variables of this process.
func GlyphsFromEnv() Glyphs {
	return GlyphsFromLocale(os.Getenv("LC_ALL"), os.Getenv("LC_CTYPE"), os.Getenv("LANG"))
}

var currentGlyphs = sync.OnceValue(GlyphsFromEnv)

// CurrentGlyphs is this process's mode, read once.
func CurrentGlyphs() Glyphs {
	return currentGlyphs()
}
