package ops

import (
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Ports of theme.rs tests.

func themeWords(t *testing.T, config *Config, words ...string) *Object {
	t.Helper()
	matches, err := Grammar(Version).Parse(append([]string{"squad"}, words...))
	if err != nil {
		t.Fatalf("%v: %v", words, err)
	}
	document, problem := runThemeCommand(config, matches.Sub.Sub)
	if problem != nil {
		t.Fatalf("%v: %v", words, problem)
	}
	return document
}

func TestThemeBareListAliasAndScopedListHaveConsistentHumanAndJSONResults(t *testing.T) {
	t.Setenv("COLORFGBG", "")
	_, config := viewFixture(t, "[board.theme]\nbase = \"terminal\"\n[squad.product.theme]\nbase = \"mono\"\n")
	bare := themeWords(t, config, "theme")
	if Encode(bare) != Encode(themeWords(t, config, "theme", "ls")) || Encode(bare) != Encode(themeWords(t, config, "theme", "list", "--json")) {
		t.Fatal("aliases differ")
	}
	if Encode(Path(bare, "effective")) != `{"base":"terminal","source":"board"}` {
		t.Fatal(Encode(bare))
	}
	themes, _ := Arr(Path(bare, "themes"))
	current := 0
	for _, theme := range themes {
		if Path(theme, "current") == true {
			current++
		}
	}
	if len(themes) != 5 || current != 1 {
		t.Fatal(Encode(themes))
	}
	human := themeText(bare, clistyle.Terminal{})
	if !strings.HasPrefix(human, "THEMES 5\n") || strings.Count(human, "●") != 1 || strings.Count(human, "board\n") != 1 || !strings.HasSuffix(human, "hint: "+themeHint+"\n") {
		t.Fatal(human)
	}
	scoped := themeWords(t, config, "theme", "ls", "--squad", "product")
	if Encode(scoped) != Encode(themeWords(t, config, "theme", "--squad", "product", "ls")) || Encode(Path(scoped, "effective")) != `{"base":"mono","source":"squad"}` {
		t.Fatal(Encode(scoped))
	}
	for _, c := range [][2]string{
		{"set", "✓ Set theme tmt-light for squad product (board only)\n"},
		{"set", "✓ Kept theme tmt-light for squad product (board only)\n"},
		{"rm", "✓ Removed board theme for squad product; token overrides kept\n"},
		{"rm", "✓ Kept squad product on the inherited theme; no override to remove\n"},
	} {
		words := []string{"theme", c[0], "--squad", "product"}
		if c[0] == "set" {
			words = []string{"theme", "set", "tmt-light", "--squad", "product"}
		}
		if got := themeText(themeWords(t, config, words...), clistyle.Terminal{}); got != c[1] {
			t.Fatal(got)
		}
	}
}

func TestThemeAutoReportsOnlyMeasuredBackgroundsAndRetainsConfigurationSource(t *testing.T) {
	path, config := viewFixture(t, "")
	plain, _ := themeReport(config, ThemeScope{}, themeBackground{})
	themes, _ := Arr(Path(plain, "themes"))
	if Encode(Path(plain, "effective")) != `{"base":"auto","source":"default","resolvedBase":null,"baseSource":"default"}` || Path(themes[0], "name") != "auto" {
		t.Fatal(Encode(plain))
	}
	if human := themeText(plain, clistyle.Terminal{}); !strings.Contains(human, "matches the terminal when the board opens") || strings.Contains(human, "detected") || strings.Contains(human, "auto (tmt)") {
		t.Fatal(human)
	}
	for _, c := range []struct {
		light bool
		name  string
	}{{true, "tmt-light"}, {false, "tmt"}} {
		detected, _ := themeReport(config, ThemeScope{}, themeBackground{c.light, true})
		if Encode(Path(detected, "effective")) != `{"base":"auto","source":"detected","resolvedBase":"`+c.name+`","baseSource":"default"}` ||
			!strings.Contains(themeText(detected, clistyle.Terminal{}), "auto ("+c.name+")") {
			t.Fatal(Encode(detected))
		}
	}
	writeFile(t, path, "[board.theme]\nbase = \"mono\"\n[squad.product.theme]\nbase = \"auto\"\n")
	config, _ = ReadConfig(path)
	concrete, _ := themeReport(config, ThemeScope{}, themeBackground{true, true})
	if Encode(Path(concrete, "effective")) != `{"base":"mono","source":"board"}` {
		t.Fatal(Encode(concrete))
	}
	scoped, _ := themeReport(config, ThemeScope{"product"}, themeBackground{true, true})
	if Path(scoped, "effective", "baseSource") != "squad" || Path(scoped, "effective", "source") != "detected" {
		t.Fatal(Encode(scoped))
	}
}

func TestUnknownThemeReportsTheRegistryAndNeverEdits(t *testing.T) {
	path, config := viewFixture(t, "")
	matches, _ := Grammar(Version).Parse([]string{"squad", "theme", "set", "dark"})
	_, err := runThemeCommand(config, matches.Sub.Sub)
	if err == nil {
		t.Fatal("accepted")
	}
	message, hint := err.human()
	if message != "Unknown theme 'dark'" {
		t.Fatal(message)
	}
	for _, base := range themeBases {
		if !strings.Contains(hint, base.name) {
			t.Fatal(hint)
		}
	}
	if readText(t, path) != "" {
		t.Fatal("edited")
	}
}

func TestColorfgbgClassifiesOnlyKnownBackgrounds(t *testing.T) {
	for value, want := range map[string][2]bool{
		"15;0": {false, true}, "0;15": {true, true}, "0;default;7": {true, true}, "default;8": {false, true},
		"0;16": {false, false}, "0": {false, false}, "a;0": {false, false}, "0;0;0;0": {false, false}, "0;": {false, false},
	} {
		if light, known := colorfgbg(value); [2]bool{light, known} != want {
			t.Fatal(value, light, known)
		}
	}
}

func writeFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}
