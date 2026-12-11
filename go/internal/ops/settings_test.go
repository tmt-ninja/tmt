package ops

import (
	"reflect"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

// Ports of the settings tests in config.rs.

func strPtr(s string) *string { return &s }

func settingEntry(t *testing.T, settings *BoardSettings, key string) BoardSetting {
	t.Helper()
	for _, entry := range settings.Entries {
		if entry.Key == key {
			return entry
		}
	}
	t.Fatalf("no %s", key)
	return BoardSetting{}
}

func TestSettingsEditsUseExistingScopesAndKeepCustomStructure(t *testing.T) {
	path, config := viewFixture(t, "[squad.x.board]\ndirection='left-right'\n[squad.x.states.working]\nsort=7 # preserve rank\n[squad.x.columns]\nshow=['member','state','task','pr_link']\npr_link={width=12}\n")
	x := strPtr("x")
	draft, err := config.PreviewSetting(x, "board.direction", "top-bottom")
	if err != nil {
		t.Fatal(err)
	}
	board, _ := draft.Board("x")
	if !reflect.DeepEqual(board.Split, simpleSplit(TopBottom, []Pane{PaneRows, PaneNotes}, []uint16{60, 40})) {
		t.Fatal(board.Split)
	}
	if layout, _ := draft.Layout("x"); layout != LayoutCrew {
		t.Fatal(layout)
	}
	writer := *config
	if _, err := writer.SetSetting(x, "board.direction", "top-bottom"); err != nil {
		t.Fatal(err)
	}
	pinned, _ := ReadConfig(path)
	if got, _ := pinned.Board("x"); !reflect.DeepEqual(got.Split, board.Split) || pinned.configItem("squad", "x", "layout") != "crew" {
		t.Fatal(got, readText(t, path))
	}
	for _, key := range []string{"direction", "panes", "sizes"} {
		if pinned.configItem("squad", "x", "board", key) == nil {
			t.Fatal(key, readText(t, path))
		}
	}
	resized, err := draft.PreviewSetting(x, "board.sizes", "[70,30]")
	if err != nil {
		t.Fatal(err)
	}
	settings, _ := resized.Settings(x, false, nil)
	if Encode(settingEntry(t, settings, "board.sizes").Value) != "[70,30]" {
		t.Fatal(settingEntry(t, settings, "board.sizes").Value)
	}
	colored, err := config.PreviewSetting(x, "states.working.color", "blue")
	if err != nil {
		t.Fatal(err)
	}
	states, _ := colored.States("x")
	working := "working"
	if colored.configItem("squad", "x", "layout") != nil || !strings.Contains(string(colored.original), "sort=7 # preserve rank") {
		t.Fatal(string(colored.original))
	}
	if color, _ := states.Color(&working); color != "blue" {
		t.Fatal(color)
	}
	if _, err := config.PreviewSetting(nil, "notes.render", "plain"); err == nil {
		t.Fatal("board-wide notes")
	}
	if _, err := config.PreviewSetting(x, "states.working.sort", "1"); err == nil {
		t.Fatal("sort is read-only")
	}
	hidden, err := config.PreviewSetting(x, "board.hidden_columns", "[\"pr_link\"]")
	if err != nil {
		t.Fatal(err)
	}
	hiddenRows, _ := hidden.Rows("x")
	rows, _ := config.Rows("x")
	if !reflect.DeepEqual(hiddenRows.Columns, rows.Columns) || !strings.Contains(string(hidden.original), "pr_link={width=12}") {
		t.Fatal(string(hidden.original))
	}
	tabs, err := config.PreviewSetting(x, "tabs.hide", "[\"leads\"]")
	if err != nil {
		t.Fatal(err)
	}
	if policy, _ := tabs.Tabs(); !reflect.DeepEqual(policy.Hide, []string{tabLeads}) || tabs.configItem("tabs") == nil || tabs.configItem("squad", "x", "tabs") != nil {
		t.Fatal(policy.Hide, string(tabs.original))
	}
	writeFile(t, path, "[squad.x.board]\nlayout={direction='left-right',sizes=[60,40],panes=['rows',{direction='top-bottom',sizes=[50,50],panes=['notes','detail']}]}\n")
	config, _ = ReadConfig(path)
	before := string(config.original)
	if config.CanEditSetting("board.panes", x) {
		t.Fatal("nested panes editable")
	}
	if _, err := config.PreviewSetting(x, "board.panes", "[\"rows\"]"); err == nil || !strings.Contains(err.Message, "Nested") {
		t.Fatal(err)
	}
	plain, err := config.PreviewSetting(x, "notes.render", "plain")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := plain.Board("x"); !reflect.DeepEqual(got, func() Board { b, _ := config.Board("x"); return b }()) {
		t.Fatal(got)
	}
	if string(config.original) != before {
		t.Fatal("preview changed the config")
	}
}

func TestSettingDraftsPreserveGridsAndRefuseInvalidOrChangedFiles(t *testing.T) {
	original := "# kept\nopaque='keep me'\n[squad.x.rows]\ncolumns=[{name='member'},{name='state'},{name='task'},{name='pr_link'}]\nlines=[['member','state',{field='task',span=2}],[{field='member',span=4}]]\n[squad.x.board]\nrefresh='5s' # retain\n"
	path, config := viewFixture(t, original)
	x := strPtr("x")
	opening, _ := config.Rows("x")
	draft, err := config.PreviewSetting(x, "board.hidden_columns", "[\"pr_link\"]")
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := draft.Rows("x")
	if !reflect.DeepEqual(rows.Lines, opening.Lines) || !reflect.DeepEqual(rows.Columns, opening.Columns) || !reflect.DeepEqual(rows.HiddenColumns, []string{"pr_link"}) {
		t.Fatal(rows.HiddenColumns)
	}
	if readText(t, path) != original {
		t.Fatal("preview wrote")
	}
	for _, value := range []string{"[\"unknown\"]", "[\"state\",\"state\"]", "[\"member\",\"state\",\"task\",\"pr_link\"]"} {
		if _, err := config.SetSetting(x, "board.hidden_columns", value); err == nil || !strings.Contains(err.Message, "squad.x.board.hidden_columns") {
			t.Fatal(value, err)
		}
		if readText(t, path) != original {
			t.Fatal("refused edit wrote")
		}
	}
	if _, err := config.SetSetting(x, "bind.o", "run touch /never"); err == nil {
		t.Fatal("bind is not a setting")
	}
	if _, err := config.SetSetting(x, "board.refresh", "0s"); err == nil {
		t.Fatal("0s refresh")
	}
	if _, err := config.SetSetting(x, "board.refresh", "10s"); err != nil {
		t.Fatal(err)
	}
	if saved := readText(t, path); !strings.Contains(saved, "# kept") || !strings.Contains(saved, "# retain") || !strings.Contains(saved, "opaque='keep me'") {
		t.Fatal(saved)
	}
	for _, value := range []string{"[\"pr_link\"]", "[]"} {
		if _, err := config.SetSetting(x, "board.hidden_columns", value); err != nil {
			t.Fatal(err)
		}
	}
	if rows, _ := config.Rows("x"); !reflect.DeepEqual(rows, opening) {
		t.Fatal(rows)
	}
	writeFile(t, path, "# external editor\n")
	if _, err := config.SetSetting(x, "notes.render", "plain"); err == nil || err.Code != "SQUAD_CONFIG_CHANGED" {
		t.Fatal(err)
	}
	if readText(t, path) != "# external editor\n" {
		t.Fatal("overwrote")
	}
}

func TestSettingsViewPreviewAndSaveShareTheCatalogWriterAndCustomRefusal(t *testing.T) {
	path, config := viewFixture(t, "# preserved\n[squad.x]\nlayout='crew'\n")
	x := strPtr("x")
	before := readText(t, path)
	if board, _ := config.Board("x"); !board.Members || !config.CanEditSetting("board.view", x) {
		t.Fatal("members view")
	}
	draft, err := config.PreviewSetting(x, "board.view", "team")
	if err != nil {
		t.Fatal(err)
	}
	if readText(t, path) != before {
		t.Fatal("preview wrote")
	}
	if board, _ := draft.Board("x"); !reflect.DeepEqual(board, factoryBoard(ViewTeam)) {
		t.Fatal(board)
	}
	if changed, err := config.SetSetting(x, "board.view", "team"); err != nil || !changed {
		t.Fatal(changed, err)
	}
	reread, _ := ReadConfig(path)
	if a, _ := reread.Board("x"); !reflect.DeepEqual(a, factoryBoard(ViewTeam)) {
		t.Fatal(a)
	}
	if layout, _ := config.Layout("x"); layout != LayoutCrew {
		t.Fatal(layout)
	}
	if _, err := config.SetSetting(nil, "board.view", "members"); err != nil {
		t.Fatal(err)
	}
	if board, _ := config.Board("y"); !board.Members {
		t.Fatal("global members")
	}
	before = readText(t, path)
	if _, err := config.SetSetting(nil, "board.view", "bogus"); err == nil || readText(t, path) != before {
		t.Fatal("bogus view")
	}
	writeFile(t, path, "[squad.x.board]\npanes=['rows']\n")
	config, _ = ReadConfig(path)
	if config.CanEditSetting("board.view", x) {
		t.Fatal("custom view editable")
	}
	if _, err := config.PreviewSetting(x, "board.view", "team"); err == nil {
		t.Fatal("custom accepted")
	}
	if _, err := config.PreviewSetting(nil, "board.view", "team"); err != nil {
		t.Fatal(err)
	}
	if board, _ := config.Board("x"); board.Members {
		t.Fatal("custom board is members")
	}
}

func TestSettingsShowProjectsSourcesAndText(t *testing.T) {
	_, config := viewFixture(t, "[board]\nrefresh = \"off\"\n[squad.x]\nlayout = \"crew\"\n")
	settings, err := config.Settings(strPtr("x"), true, nil)
	if err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]string{
		"layout": `"crew" squad.x.layout`, "board.refresh": `"off" board.refresh`, "board.view": `"members" default:members`,
		"terminal.scrollback": `10000 default:10000`, "board.startup_tab": `"last" default:last`, "theme.base": `"auto" default:auto`,
		"bind.enter": `"jump" host preset:tmux`, "notes.render": `"markdown" default:markdown`,
	} {
		entry := settingEntry(t, settings, key)
		if got := Encode(entry.Value) + " " + entry.Source; got != want {
			t.Fatalf("%s: %s", key, got)
		}
	}
	if !settingEntry(t, settings, "board.refresh").Editable || settingEntry(t, settings, "board.mode").Editable {
		t.Fatal("editability")
	}
	text := settingsText(settings.Value(), clistyle.Terminal{})
	if !strings.HasPrefix(text, "SETTINGS\n") || !strings.Contains(text, "context") || !strings.Contains(text, "[from squad.x.layout; editable]") {
		t.Fatal(text)
	}
	for _, scope := range allKeyScopes {
		for event, action := range defaultBindings(scope) {
			if action.Text == "" {
				t.Fatal(scope, event)
			}
		}
	}
}
