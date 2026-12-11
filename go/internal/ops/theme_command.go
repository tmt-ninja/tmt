package ops

import (
	"sort"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// `tmt ops squad theme` (theme.rs) and the layered board theme (config.rs,
// look.rs board_theme).

const themeHint = "board only; tmt config show shows the CLI theme and its file"

var themeBases = []struct{ name, description string }{
	{"auto", "match your terminal (light or dark)"},
	{"tmt", "soft truecolor for dark terminals"},
	{"tmt-light", "the same palette for light terminals"},
	{"terminal", "your terminal's own 16 colors"},
	{"mono", "bold and dim only"},
}

// themeBaseName is the base's configuration name.
func themeBaseName(theme clistyle.Theme) string {
	return map[clistyle.ThemeBase]string{clistyle.ThemeDark: "tmt", clistyle.ThemeLight: "tmt-light", clistyle.ThemeTerminal: "terminal",
		clistyle.ThemeMono: "mono", clistyle.ThemeAuto: "auto"}[theme.Base]
}

func validThemeBase(name string) bool {
	for _, base := range themeBases {
		if base.name == name {
			return true
		}
	}
	return false
}

// parseThemeLayer is Theme::parse over ordered settings: the first bad
// setting in order is the one reported, and later settings win.
func parseThemeLayer(place string, settings [][2]string) (clistyle.Theme, string) {
	merged := map[string]string{}
	for _, setting := range settings {
		if _, err := clistyle.ParseTheme(place, map[string]string{setting[0]: setting[1]}); err != nil {
			return clistyle.Theme{}, err.Error()
		}
		merged[setting[0]] = setting[1]
	}
	theme, err := clistyle.ParseTheme(place, merged)
	if err != nil {
		return clistyle.Theme{}, err.Error()
	}
	return theme, ""
}

// themeSettings reads a theme table's string settings in order.
func themeSettings(item any, place string) ([][2]string, *SquadError) {
	if item == nil {
		return nil, nil
	}
	table, ok := TableLike(item)
	if !ok {
		return nil, invalidConfig("`" + place + "` must be a table.")
	}
	var settings [][2]string
	for _, key := range table.Keys() {
		text, ok := table.Get(key).(string)
		if !ok {
			return nil, invalidConfig("`" + place + "." + key + "` must be a string.")
		}
		settings = append(settings, [2]string{key, text})
	}
	return settings, nil
}

func (c *Config) boardTheme() ([][2]string, *SquadError) {
	item := c.document.Get("board")
	if item == nil {
		return nil, nil
	}
	board, ok := TableLike(item)
	if !ok {
		return nil, invalidConfig("`board` must be a table.")
	}
	return themeSettings(board.Get("theme"), "board.theme")
}

func (c *Config) squadTheme(squad string) ([][2]string, *SquadError) {
	own, err := c.squadTable(squad)
	if err != nil {
		return nil, err
	}
	return themeSettings(own.Get("theme"), "squad."+squad+".theme")
}

type themeProblem struct {
	global  bool
	message string
}

// boardThemeLayers is look::board_theme.
func boardThemeLayers(global, board, squad [][2]string, place string) (clistyle.Theme, *themeProblem) {
	if _, problem := parseThemeLayer("theme", global); problem != "" {
		return clistyle.Theme{}, &themeProblem{true, problem}
	}
	if _, problem := parseThemeLayer("board.theme", board); problem != "" {
		return clistyle.Theme{}, &themeProblem{false, problem}
	}
	if _, problem := parseThemeLayer(place, squad); problem != "" {
		return clistyle.Theme{}, &themeProblem{false, problem}
	}
	base := "auto"
	for _, layer := range [][][2]string{global, board, squad} {
		for _, setting := range layer {
			if setting[0] == "base" {
				base = setting[1]
			}
		}
	}
	merged := [][2]string{{"base", base}}
	for _, layer := range [][][2]string{global, board, squad} {
		for _, setting := range layer {
			if setting[0] != "base" {
				merged = append(merged, setting)
			}
		}
	}
	theme, problem := parseThemeLayer(place, merged)
	if problem != "" {
		return clistyle.Theme{}, &themeProblem{false, problem}
	}
	return theme, nil
}

// Theme is the squad's board theme and, when the CLI theme is broken, why
// the board ignores it.
func (c *Config) Theme(squad string) (clistyle.Theme, string, *SquadError) {
	place := "squad." + squad + ".theme"
	own, err := c.squadTheme(squad)
	if err != nil {
		return clistyle.Theme{}, "", err
	}
	board, err := c.boardTheme()
	if err != nil {
		return clistyle.Theme{}, "", err
	}
	global, notice := c.globalTheme, c.themeError
	if notice != "" {
		global = nil
	}
	theme, problem := boardThemeLayers(global, board, own, place)
	if problem != nil && problem.global {
		notice = problem.message
		theme, problem = boardThemeLayers(nil, board, own, place)
	}
	if problem != nil {
		return clistyle.Theme{}, "", invalidConfig(problem.message)
	}
	if notice != "" {
		notice += "; the board ignores the invalid CLI theme"
	}
	return theme, notice, nil
}

// ThemeSource is where the effective base comes from.
func (c *Config) ThemeSource(squad string) (string, *SquadError) {
	_, notice, err := c.Theme(squad)
	if err != nil {
		return "", err
	}
	own, _ := c.squadTheme(squad)
	board, _ := c.boardTheme()
	for _, layer := range []struct {
		source   string
		settings [][2]string
	}{{"squad", own}, {"board", board}, {"cli", c.globalTheme}} {
		if layer.source == "cli" && notice != "" {
			continue
		}
		for _, setting := range layer.settings {
			if setting[0] == "base" {
				return layer.source, nil
			}
		}
	}
	return "default", nil
}

type ThemeScope = ViewScope

func (s ViewScope) themePath() []string {
	if s.Squad == "" {
		return []string{"board", "theme", "base"}
	}
	return []string{"squad", s.Squad, "theme", "base"}
}

// SetThemeBase saves base for scope ("" removes only the base).
func (c *Config) SetThemeBase(scope ThemeScope, base string) (bool, *SquadError) {
	document, err := parseEditDocument(string(c.original))
	if err != nil {
		return false, invalidConfig(c.path + ": " + err.Error())
	}
	path := scope.themePath()
	var problem error
	switch old, same := c.viewText(path); {
	case base == "":
		problem = document.removeSetting(path, false)
	case !same || old != base:
		// An existing base keeps its decoration, as token overrides stay.
		problem = document.insertSetting(path, strconv.Quote(base))
	}
	if failure, ok := problem.(editPathError); ok {
		return false, invalidConfig("`" + strings.Join(failure.path, ".") + "` must be a table to edit its base.")
	}
	draft, squadErr := c.draftConfig(document)
	if squadErr != nil {
		return false, squadErr
	}
	if _, _, err := draft.Theme(scope.Squad); err != nil {
		return false, err
	}
	if _, _, err := draft.RefreshSetting(scope.Squad); err != nil {
		return false, err
	}
	changed := string(draft.original) != string(c.original)
	return changed, c.write(func(edit *editDocument) *SquadError {
		*edit = *document
		return nil
	})
}

// terminalBackground is COLORFGBG's light (true) or dark (false) background.
func terminalBackground() (light, known bool) {
	value, ok := invoke.LookupEnv("COLORFGBG")
	if !ok {
		return false, false
	}
	return colorfgbg(value)
}

func colorfgbg(value string) (light, known bool) {
	fields := strings.Split(value, ";")
	if len(fields) < 2 || len(fields) > 3 {
		return false, false
	}
	component := func(field string) bool {
		return field == "default" || field != "" && strings.Trim(field, "0123456789") == ""
	}
	if !component(fields[0]) || !component(fields[1]) {
		return false, false
	}
	background := fields[len(fields)-1]
	if background == "" || strings.Trim(background, "0123456789") != "" {
		return false, false
	}
	n, err := strconv.ParseUint(background, 10, 8)
	switch {
	case err != nil:
		return false, false
	case n <= 6 || n == 8:
		return false, true
	case n <= 15:
		return true, true
	}
	return false, false
}

type themeBackground struct{ light, known bool }

func themeReport(config *Config, scope ThemeScope, signal themeBackground) (*Object, *SquadError) {
	theme, notice, err := config.Theme(scope.Squad)
	if err != nil {
		return nil, err
	}
	source, err := config.ThemeSource(scope.Squad)
	if err != nil {
		return nil, err
	}
	base := themeBaseName(theme)
	effective := Obj("base", base, "source", source)
	if base == "auto" {
		var resolved any
		if signal.known {
			resolved = themeBaseName(theme.Resolve(signal.light))
		}
		effective.Set("resolvedBase", resolved)
		effective.Set("baseSource", source)
		if signal.known {
			effective.Set("source", "detected")
		}
	}
	names := make([]int, len(themeBases))
	for i := range names {
		names[i] = i
	}
	sort.SliceStable(names, func(i, j int) bool { return themeBases[names[i]].name < themeBases[names[j]].name })
	themes := []any{}
	for _, i := range names {
		themes = append(themes, Obj("name", themeBases[i].name, "description", themeBases[i].description, "current", themeBases[i].name == base))
	}
	var noticeValue any
	if notice != "" {
		noticeValue = notice
	}
	return Obj("action", "ls", "scope", scope.value(), "boardOnly", true, "effective", effective, "themes", themes, "notice", noticeValue), nil
}

func runThemeCommand(config *Config, sub *Matches) (*Object, *SquadError) {
	action, flags := "ls", sub
	if sub.Sub != nil {
		action, flags = sub.Sub.Command.Spec.Name, sub.Sub
	}
	name, ok := flags.Value("squad")
	if !ok {
		name, ok = sub.Value("squad")
	}
	scope := ThemeScope{}
	if ok {
		if !validSquadName(name) {
			return nil, squadNameInvalid(name)
		}
		scope.Squad = name
	}
	switch action {
	case "set":
		base, _ := flags.Value("name")
		if !validThemeBase(base) {
			return nil, hintedError("SQUAD_THEME_UNKNOWN", "Unknown theme '"+base+"'", "; ", "tmt ops sq theme set <name>; choose auto, tmt, tmt-light, terminal, mono")
		}
		changed, err := config.SetThemeBase(scope, base)
		if err != nil {
			return nil, err
		}
		return Obj("action", "set", "scope", scope.value(), "base", base, "changed", changed, "boardOnly", true), nil
	case "rm":
		changed, err := config.SetThemeBase(scope, "")
		if err != nil {
			return nil, err
		}
		return Obj("action", "rm", "scope", scope.value(), "changed", changed, "boardOnly", true), nil
	}
	light, known := terminalBackground()
	return themeReport(config, scope, themeBackground{light, known})
}

func themeText(document any, term clistyle.Terminal) string {
	text := func(value any) string { s, _ := Str(value); return s }
	scope := ThemeScope{text(Path(document, "scope"))}
	var b strings.Builder
	switch Path(document, "action") {
	case "ls":
		rows := clistyle.NewTable(clistyle.ColumnFixed, clistyle.ColumnName, clistyle.ColumnDetail, clistyle.ColumnFixed)
		themes, _ := Arr(Path(document, "themes"))
		for _, base := range themes {
			current := Path(base, "current") == true
			name := text(Path(base, "name"))
			automatic := current && name == "auto"
			resolved, hasResolved := Str(Path(document, "effective", "resolvedBase"))
			label, description := name, text(Path(base, "description"))
			if automatic && hasResolved {
				label = "auto (" + resolved + ")"
			}
			if automatic && !hasResolved {
				description = "matches the terminal when the board opens"
			}
			mark, source := "", ""
			if current {
				mark, source = "●", text(Path(document, "effective", "source"))
			}
			rows.AddRow(clistyle.Cell{Text: mark}, clistyle.Cell{Text: label},
				clistyle.Cell{Text: description, Token: clistyle.TokenDim}, clistyle.Cell{Text: source, Token: clistyle.TokenDim})
		}
		_ = clistyle.WriteList(&b, term, []clistyle.ListSection{{Title: "THEMES", Count: intPtr(len(themeBases)), Rows: rows,
			Note: text(Path(document, "notice")), Hint: themeHint}})
	case "set":
		verb := "Kept"
		if Path(document, "changed") == true {
			verb = "Set"
		}
		_ = clistyle.WriteSuccess(&b, term, verb+" theme "+text(Path(document, "base"))+" for "+scope.label()+" (board only)")
	case "rm":
		message := "Kept " + scope.label() + " on the inherited theme; no override to remove"
		if Path(document, "changed") == true {
			message = "Removed board theme for " + scope.label() + "; token overrides kept"
		}
		_ = clistyle.WriteSuccess(&b, term, message)
	}
	return b.String()
}

func (a *app) runTheme(sub *Matches) int {
	outcome, err := func() (Outcome, *SquadError) {
		core, err := discoverCore()
		if err != nil {
			return Outcome{}, err
		}
		config, err := LoadConfig(core)
		if err != nil {
			return Outcome{}, err
		}
		if err := MigrateMe(core, config); err != nil {
			return Outcome{}, err
		}
		document, err := runThemeCommand(config, sub)
		if err != nil {
			return Outcome{}, err
		}
		return done(document), nil
	}()
	return a.finishOutcome(outcome, err, func(term clistyle.Terminal) string {
		return themeText(outcome.Document, term)
	}, nil)
}
