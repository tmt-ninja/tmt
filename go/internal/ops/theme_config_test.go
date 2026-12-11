package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Ports of the theme tests in config.rs.

func styleOf(theme clistyle.Theme, role clistyle.Role) string {
	return theme.Paint(role, clistyle.TrueColor, "x")
}

func mustTheme(t *testing.T, config *Config, squad string) (clistyle.Theme, string) {
	t.Helper()
	theme, notice, err := config.Theme(squad)
	if err != nil {
		t.Fatal(err)
	}
	return theme, notice
}

func TestThemeBaseEditsKeepTheExactSurroundingDocumentAndTokens(t *testing.T) {
	original := "# personal board\nopaque = { future = 42 }\n\n[board]\nrefresh = \"off\" # manual\n\n[board.theme] # colors\nbase = \"tmt\" # dark\naccent = \"blue\"\n\n[squad.product.theme]\nwaiting = \"red\" # attention\n"
	path, config := viewFixture(t, original)
	if changed, err := config.SetThemeBase(ThemeScope{}, "tmt-light"); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if got := readText(t, path); got != strings.Replace(original, "base = \"tmt\"", "base = \"tmt-light\"", 1) {
		t.Fatal(got)
	}
	theme, _ := mustTheme(t, config, "product")
	expected, _ := clistyle.ParseTheme("expected", map[string]string{"waiting": "red"})
	if theme.Base != clistyle.ThemeLight || styleOf(theme, clistyle.RoleWaiting) != styleOf(expected, clistyle.RoleWaiting) {
		t.Fatal(theme)
	}
	if changed, err := config.SetThemeBase(ThemeScope{}, ""); err != nil || !changed {
		t.Fatal(changed, err)
	}
	if got := readText(t, path); got != strings.Replace(original, "base = \"tmt\" # dark\n", "", 1) {
		t.Fatal(got)
	}
	if source, _ := config.ThemeSource("product"); source != "default" {
		t.Fatal(source)
	}
	if changed, _ := config.SetThemeBase(ThemeScope{}, ""); changed {
		t.Fatal("removed twice")
	}
}

func TestThemeLayersResolveEachTokenAndReportTheBaseSource(t *testing.T) {
	_, config := viewFixture(t, "[board.theme]\nbase = \"terminal\"\naccent = \"green\"\n[squad.product.theme]\nbase = \"mono\"\nwaiting = \"blue\"\n")
	config.applyGlobalTheme(decodeText(t, `{"resolved":{"theme":{"base":"tmt-light","accent":"red","blocked":"yellow"}}}`))
	actual, _ := mustTheme(t, config, "product")
	expected, _ := clistyle.ParseTheme("expected", map[string]string{"base": "mono", "accent": "green", "waiting": "blue", "blocked": "yellow"})
	for role := clistyle.RoleText; role <= clistyle.RoleConversation; role++ {
		if styleOf(actual, role) != styleOf(expected, role) {
			t.Fatal(role)
		}
	}
	steps := []struct {
		scope  ThemeScope
		base   clistyle.ThemeBase
		source string
	}{{ThemeScope{"product"}, clistyle.ThemeTerminal, "board"}, {ThemeScope{}, clistyle.ThemeLight, "cli"}}
	if source, _ := config.ThemeSource("product"); source != "squad" {
		t.Fatal(source)
	}
	for _, step := range steps {
		if _, err := config.SetThemeBase(step.scope, ""); err != nil {
			t.Fatal(err)
		}
		theme, _ := mustTheme(t, config, "product")
		if source, _ := config.ThemeSource("product"); theme.Base != step.base || source != step.source {
			t.Fatal(theme.Base, source)
		}
	}
	config.applyGlobalTheme(decodeText(t, `{"resolved":{"theme":{"base":"invalid"}}}`))
	if source, _ := config.ThemeSource("product"); source != "default" {
		t.Fatal(source)
	}
	if _, notice := mustTheme(t, config, "product"); notice == "" {
		t.Fatal("no notice")
	}
}

func TestThemeNoopPreservesQuotedBytesAndDoesNotPublish(t *testing.T) {
	original := "[board.theme]\nbase = 'mono' # untouched\n"
	path, config := viewFixture(t, original)
	before, _ := os.Stat(path)
	if changed, err := config.SetThemeBase(ThemeScope{}, "mono"); err != nil || changed {
		t.Fatal(changed, err)
	}
	if changed, err := config.SetThemeBase(ThemeScope{"other"}, ""); err != nil || changed {
		t.Fatal(changed, err)
	}
	after, _ := os.Stat(path)
	if readText(t, path) != original || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("published")
	}
}

func TestThemeEditsCreateValidTablesAndPreserveInlineOverrides(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ops.toml")
	config, err := ReadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := config.SetThemeBase(ThemeScope{}, ""); err != nil || changed {
		t.Fatal(changed, err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("created")
	}
	if _, err := config.SetThemeBase(ThemeScope{"product"}, "mono"); err != nil {
		t.Fatal(err)
	}
	reread, _ := ReadConfig(path)
	if theme, _ := mustTheme(t, reread, "product"); theme.Base != clistyle.ThemeMono {
		t.Fatal(theme.Base)
	}
	writeFile(t, path, "board = { theme = { base = \"tmt\", accent = \"blue\" }, refresh = \"off\" } # inline\n")
	config, _ = ReadConfig(path)
	if _, err := config.SetThemeBase(ThemeScope{}, "terminal"); err != nil {
		t.Fatal(err)
	}
	if got := readText(t, path); got != "board = { theme = { base = \"terminal\", accent = \"blue\" }, refresh = \"off\" } # inline\n" {
		t.Fatal(got)
	}
}

func TestInvalidBoardThemeIsNotHiddenByASquadOverrideOrWritten(t *testing.T) {
	for _, bad := range []string{"waiting = \"orange\"", "waiting = 42", "unexpected = \"red\""} {
		original := "[board.theme]\n" + bad + "\n[squad.product.theme]\nbase = \"mono\"\nwaiting = \"blue\"\n"
		path, config := viewFixture(t, original)
		if _, _, err := config.Theme("product"); err == nil || !strings.Contains(err.Message, "board.theme") {
			t.Fatal(bad, err)
		}
		if _, err := config.SetThemeBase(ThemeScope{"product"}, "tmt"); err == nil {
			t.Fatal(bad)
		}
		if readText(t, path) != original {
			t.Fatal("written")
		}
	}
}

func TestTheBoardThemeLayersTheSquadOverTheGlobalOne(t *testing.T) {
	_, config := viewFixture(t, "[squad.product.theme]\nwaiting = \"#010203\"\n[squad.bad.theme]\nwaiting = \"orange\"\n[squad.odd]\ntheme = \"mono\"\n")
	config.applyGlobalTheme(decodeText(t, `{"resolved":{"theme":{"base":"mono","accent":"blue"}},"themeError":null}`))
	theme, notice := mustTheme(t, config, "product")
	if theme.Base != clistyle.ThemeMono || notice != "" {
		t.Fatal(theme.Base, notice)
	}
	if other, _ := mustTheme(t, config, "other"); styleOf(theme, clistyle.RoleWaiting) == styleOf(other, clistyle.RoleWaiting) {
		t.Fatal("the squad's override applies to its own board only")
	}
	failure := func(squad string) string {
		_, _, err := config.Theme(squad)
		if err == nil {
			t.Fatal(squad)
		}
		return err.Message
	}
	if !strings.Contains(failure("bad"), "`squad.bad.theme.waiting`") || !strings.Contains(failure("odd"), "`squad.odd.theme` must be a table") {
		t.Fatal(failure("bad"), failure("odd"))
	}
	config.applyGlobalTheme(decodeText(t, `{"resolved":{"theme":{}},"themeError":{"key":"theme.base","message":"unknown base dark."}}`))
	theme, notice = mustTheme(t, config, "product")
	if theme.Base != clistyle.ThemeAuto || notice != "theme.base unknown base dark; the board ignores the invalid CLI theme" {
		t.Fatal(theme.Base, notice)
	}
	config.applyGlobalTheme(decodeText(t, `{"resolved":{"theme":{"base":"dark"}},"themeError":null}`))
	fallback, notice := mustTheme(t, config, "product")
	if fallback.Base != clistyle.ThemeAuto || styleOf(fallback, clistyle.RoleWaiting) != styleOf(theme, clistyle.RoleWaiting) ||
		!strings.HasPrefix(notice, "`theme.base`") || !strings.HasSuffix(notice, "; the board ignores the invalid CLI theme") {
		t.Fatal(fallback.Base, notice)
	}
	if !strings.Contains(failure("bad"), "`squad.bad.theme.waiting`") {
		t.Fatal(failure("bad"))
	}
}
