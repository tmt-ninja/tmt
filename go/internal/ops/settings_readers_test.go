package ops

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

// Ports of config.rs reader tests: ask_lead, obsolete keys, startup tab,
// terminal scrollback, refresh and notes render.

func TestAskLeadLayersAndWriterValidateBeforePublication(t *testing.T) {
	path, config := viewFixture(t, "[board]\nask_lead = 'Global question'\n[squad.x.board]\nask_lead = 'Scoped question'\n")
	if x, _ := config.AskLead("x"); x != "Scoped question" {
		t.Fatal(x)
	}
	if y, _ := config.AskLead("y"); y != "Global question" {
		t.Fatal(y)
	}
	if _, err := config.SetSetting(strPtr("x"), "board.ask_lead", "New scoped question"); err != nil {
		t.Fatal(err)
	}
	if _, err := config.SetSetting(nil, "board.ask_lead", "New global question"); err != nil {
		t.Fatal(err)
	}
	reread, _ := ReadConfig(path)
	if x, _ := reread.AskLead("x"); x != "New scoped question" {
		t.Fatal(x)
	}
	if y, _ := config.AskLead("y"); y != "New global question" {
		t.Fatal(y)
	}
	before := readText(t, path)
	for _, invalid := range []string{"", "   ", "two\nlines"} {
		if _, err := config.SetSetting(nil, "board.ask_lead", invalid); err == nil || readText(t, path) != before {
			t.Fatalf("%q", invalid)
		}
	}
	if _, err := config.PreviewSetting(nil, "board.ask_lead", strings.Repeat("q", 4001)); err == nil {
		t.Fatal("4001 characters")
	}
}

func TestObsoleteBoardKeysAreIgnoredWithOneNoticeAndPreserveAuthoredTOML(t *testing.T) {
	all := tabAll
	for _, c := range [][2]string{
		{"home_replies", "board.home_replies is deprecated and ignored; e expands row details."},
		{"checklist_enter", "board.checklist_enter is deprecated and ignored; Enter opens links."},
	} {
		for _, value := range []string{"false", "true", "'tick'", "42"} {
			body := "# keep this comment\n[board]\n" + c[0] + "=" + value + "\n"
			path, config := viewFixture(t, body)
			if _, _, err := config.RefreshSetting(""); err != nil || config.obsoleteBoardNotice() != c[1] {
				t.Fatal(err, config.obsoleteBoardNotice())
			}
			shown, err := config.Settings(&all, false, nil)
			if err != nil {
				t.Fatal(err)
			}
			count := 0
			for _, notice := range shown.Notices {
				if notice == c[1] {
					count++
				}
			}
			for _, entry := range shown.Entries {
				if entry.Key == "board."+c[0] {
					t.Fatal("listed")
				}
			}
			if count != 1 || config.CanEditSetting("board."+c[0], nil) {
				t.Fatal(count)
			}
			if _, err := config.SetSetting(nil, "board."+c[0], "false"); err == nil || readText(t, path) != body {
				t.Fatal("edited")
			}
		}
	}
	both := "[board]\nhome_replies=true\nchecklist_enter='tick'\n"
	_, config := viewFixture(t, both)
	notice := config.obsoleteBoardNotice()
	if !strings.Contains(notice, "board.home_replies") || !strings.Contains(notice, "board.checklist_enter") {
		t.Fatal(notice)
	}
	_, config = viewFixture(t, "[board]\nunknown=true\n")
	if _, _, err := config.RefreshSetting(""); err == nil || config.obsoleteBoardNotice() != "" {
		t.Fatal("unknown board keys remain errors")
	}
}

func TestStartupTabSettingSavesThroughTheExistingWriterAndKeepsComments(t *testing.T) {
	path, config := viewFixture(t, "# keep\n[board]\nstartup_tab = 'last' # choice\nrefresh = '2s'\n")
	if _, err := config.SetSetting(nil, "board.startup_tab", "activity"); err != nil {
		t.Fatal(err)
	}
	saved := readText(t, path)
	if !strings.Contains(saved, "# keep") || !strings.Contains(saved, "# choice") || !strings.Contains(saved, "refresh = '2s'") {
		t.Fatal(saved)
	}
	reread, _ := ReadConfig(path)
	if tab, notice := reread.StartupTab(); tab != "activity" || notice != "" {
		t.Fatal(tab, notice)
	}
	if _, err := config.SetSetting(nil, "board.startup_tab", "bad"); err == nil || readText(t, path) != saved {
		t.Fatal("bad tab")
	}
	stale, _ := ReadConfig(path)
	if _, err := config.SetSetting(nil, "board.startup_tab", "agents"); err != nil {
		t.Fatal(err)
	}
	if _, err := stale.SetSetting(nil, "board.startup_tab", "overview"); err == nil {
		t.Fatal("stale write")
	}
	if reread, _ := ReadConfig(path); func() string { tab, _ := reread.StartupTab(); return tab }() != "agents" {
		t.Fatal(readText(t, path))
	}
}

func TestTerminalScrollbackDefaultsToTenThousandLinesAndRefusesBadValues(t *testing.T) {
	read := func(body string) (int, string, *SquadError) {
		_, config := viewFixture(t, body)
		return config.TerminalScrollback()
	}
	for _, body := range []string{"", "[terminal]\n"} {
		if lines, source, err := read(body); lines != 10_000 || source != "default:10000" || err != nil {
			t.Fatal(body, lines, source, err)
		}
	}
	for text, want := range map[string]int{"0": 0, "2500": 2500, "100000": 100_000} {
		if lines, source, err := read("[terminal]\nscrollback = " + text + "\n"); lines != want || source != "terminal.scrollback" || err != nil {
			t.Fatal(text, lines, err)
		}
	}
	for _, bad := range []string{"-1", "100001", "\"10000\"", "1.5"} {
		if _, _, err := read("[terminal]\nscrollback = " + bad + "\n"); err == nil || !strings.Contains(err.Message, "from 0 to 100000") {
			t.Fatal(bad, err)
		}
	}
	if _, _, err := read("[terminal]\nhistory = 5\n"); err == nil || !strings.Contains(err.Message, "`terminal.history` is not a terminal setting") {
		t.Fatal(err)
	}
	if _, _, err := read("terminal = 5\n"); err == nil {
		t.Fatal("terminal = 5")
	}
}

func TestRefreshIsPerSquadThenGlobalThenFiveSeconds(t *testing.T) {
	refresh := func(body, squad string) (*time.Duration, *SquadError) {
		_, config := viewFixture(t, body)
		value, _, err := config.RefreshSetting(squad)
		return value, err
	}
	expect := func(body, squad string, want time.Duration) {
		t.Helper()
		if got, err := refresh(body, squad); err != nil || got == nil || *got != want {
			t.Fatal(body, got, err)
		}
	}
	expect("", "x", 5*time.Second)
	both := "[board]\nrefresh = \"2m\"\n[squad.x.board]\nrefresh = \"2s\"\n"
	expect(both, "x", 2*time.Second)
	expect(both, "y", 2*time.Minute)
	expect("[board]\nrefresh = \"60m\"\n", "x", time.Hour)
	if got, err := refresh("[board]\nrefresh = \"off\"\n", "x"); got != nil || err != nil {
		t.Fatal(got, err)
	}
	if board := newBoardFixture(t).board("[squad.x]\nlayout = \"crew\"\n[squad.x.board]\nrefresh = \"1s\"\n"); !reflect.DeepEqual(board.Panes, []Pane{PaneRows, PaneNotes}) {
		t.Fatal(board)
	}
	for _, body := range []string{
		"[board]\nrefresh = \"0s\"\n", "[board]\nrefresh = \"61m\"\n", "[board]\nrefresh = 5\n", "[board]\nrefresh = \"5\"\n",
		"[board]\nrefresh = \"5h\"\n", "[board]\nrefresh = \"1h\"\n", "[board]\nrefresh = \"fast\"\n", "[board]\npanes = [\"rows\"]\n",
		"[squad.x.board]\nrefresh = \"500ms\"\n",
	} {
		if _, err := refresh(body, "x"); err == nil || err.Code != "SQUAD_CONFIG_INVALID" {
			t.Fatal(body, err)
		}
	}
	for text, want := range map[string]time.Duration{"1s": time.Second, "+5s": 5 * time.Second, "005s": 5 * time.Second, "5m": 5 * time.Minute, "+5m": 5 * time.Minute, "60m": time.Hour, "3600s": time.Hour} {
		if got, err := readRefresh(text, "board.refresh"); err != nil || *got != want {
			t.Fatal(text, got, err)
		}
	}
	for _, place := range []string{"board.refresh", "squad.x.board.refresh"} {
		for _, text := range []string{"5分", "5秒"} {
			if _, err := readRefresh(text, place); err == nil || err.Code != "SQUAD_CONFIG_INVALID" || !strings.Contains(err.Message, place) {
				t.Fatal(text, err)
			}
		}
	}
}

func TestNotesRenderDefaultsToMarkdownAndAcceptsPlain(t *testing.T) {
	render := func(body string) (string, *SquadError) {
		_, config := viewFixture(t, body)
		value, _, err := config.notesSetting("x")
		return value, err
	}
	if got, _ := render(""); got != "markdown" {
		t.Fatal(got)
	}
	if got, _ := render("[squad.x.notes]\nrender = \"plain\"\n"); got != "plain" {
		t.Fatal(got)
	}
	for _, body := range []string{"[squad.x.notes]\nrender = \"html\"\n", "[squad.x.notes]\nwrap = false\n", "[squad.x]\nnotes = \"plain\"\n"} {
		if _, err := render(body); err == nil || err.Code != "SQUAD_CONFIG_INVALID" {
			t.Fatal(body, err)
		}
	}
}
