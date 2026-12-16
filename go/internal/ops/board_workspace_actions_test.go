package ops

import (
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestWorkspaceActionsWeb(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	core := fakeTMT(t, `test "$*" = 'remote open --open' || exit 1
printf '\n  opened web  \nsecond\n'`)
	for _, mouse := range []bool{false, true} {
		if mouse {
			(&BoardSession{app: a}).Draw(160, 40)
			if a.webArea == nil {
				t.Fatal("Web not painted")
			}
			a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: a.webArea.X, Row: a.webArea.Y})
		} else {
			a.key(plainKey(tui.CharKey('g')))
		}
		if jobs := runJobs(t, a, core); len(jobs) != 1 || a.notice == nil || a.notice.text != "opened web" {
			t.Fatalf("mouse=%v jobs=%v notice=%+v", mouse, jobs, a.notice)
		}
	}
	for msg, want := range map[string]string{"official extension remote not installed": "extension install remote", "Remote is not running": "remote serve", "other failure": "other failure"} {
		_, err := openWeb(fakeTMT(t, "echo '"+msg+"' >&2; exit 2"))
		if err == nil || !strings.Contains(err.Message, want) {
			t.Fatalf("error %v", err)
		}
	}
}

func TestWorkspaceActionsRangeAndSort(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	config, err := configAt(t, sceneConfig+"[bind]\nV = 'reverse-sort'\nU = 'cycle-tok-range'\n")
	if err != nil {
		t.Fatal(err)
	}
	s := a.snapshot()
	if err := s.configure(config); err != nil {
		t.Fatal(err)
	}
	s.Preferences.Sort = SortName
	s.Roster.Squads = append(s.Roster.Squads, OpsSquad{RoomID: "second", Name: "Alice", Observation: ObservationComplete})
	selected := *a.workspace.Selected
	first := a.selectedIndex()
	a.key(plainKey(tui.CharKey('V')))
	if !a.order().reversed || first == a.selectedIndex() || *a.workspace.Selected != selected {
		t.Fatalf("order %+v, before %d rows %v", a.order(), first, targetsOf(a.rows()))
	}
	w := ActivityWindow(len(chartRange) - 1)
	a.leaderboard.pending = &w
	a.syncChartRange()
	a.key(plainKey(tui.CharKey('U')))
	if a.liveWindowChoice() != 0 {
		t.Fatalf("TOK %v", a.liveWindowChoice())
	}
	a.tab = TabActivity
	a.key(plainKey(tui.CharKey('d')))
	if a.liveWindowChoice() != w {
		t.Fatalf("previous %v", a.liveWindowChoice())
	}
}

func TestWorkspaceActionsManage(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.workspace.Selected = ptr(squadTarget(sceneRoom))
	a.key(plainKey(tui.CharKey('e')))
	if a.menu == nil || len(a.menu.entries) != 7 {
		t.Fatalf("manage %+v", a.menu)
	}
	a.workspace.Selected = ptr(poolTarget())
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if a.confirm != nil || a.notice == nil || !strings.Contains(a.notice.text, "changed") {
		t.Fatal("stale management choice")
	}
	a.workspace.Selected = ptr(squadTarget(sceneRoom))
	a.key(plainKey(tui.CharKey('e')))
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if a.confirm == nil {
		t.Fatal("no hide review")
	}
	a.key(plainKey(tui.CharKey('n')))
	if a.confirm != nil || a.snapshot().Preferences.Hidden[sceneRoom] {
		t.Fatal("cancel hid squad")
	}
}

func TestTerminalRename(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	builtIn(a)
	id := "term_" + strings.Repeat("03", 16)
	core, _ := recordingTMT(t, `{"terminalId":"`+id+`","socket":"/tmp/t3.sock","busy":false,"createdMs":3,"shell":"zsh"}`)
	a.key(plainKey(tui.CharKey('t')))
	runJobs(t, a, core)
	for _, value := range []string{`"Build"`, "null"} {
		a.key(plainKey(tui.CharKey('e')))
		if a.namePrompt == nil {
			t.Fatal("no terminal rename")
		}
		(&BoardSession{app: a}).Draw(160, 40)
		if value == "null" {
			for range 5 {
				a.key(plainKey(tui.KeyCode{Kind: tui.KeyBackspace}))
			}
		} else {
			a.paste("Build")
		}
		a.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
		core, file := recordingTMT(t, `{"terminalId":"`+id+`","name":`+value+`}`)
		runJobs(t, a, core)
		raw, _ := os.ReadFile(file)
		_, r := a.selectedTerminal()
		if !strings.Contains(string(raw), `"operation":"terminal.rename"`) || !strings.Contains(string(raw), `"terminalId":"`+id+`"`) || !strings.Contains(string(raw), `"name":`+value) || r == nil || value == "null" && r.name != nil || value != "null" && r.title() != "Build" {
			t.Fatalf("rename %s raw=%s row=%+v notice=%+v", value, raw, r, a.notice)
		}
	}
	a.key(plainKey(tui.CharKey('e')))
	_, r := a.selectedTerminal()
	r.ended = true
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	a.key(plainKey(tui.CharKey('e')))
	if a.namePrompt != nil || len(a.TakeJobs()) > 0 {
		t.Fatal("ended terminal renamed")
	}
}

func TestMigrationHelp(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	text := "[board]\nlayout='stack'\nask_lead=true\n"
	c, err := configAt(t, text)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.snapshot().configure(c); err != nil {
		t.Fatal(err)
	}
	a.key(plainKey(tui.CharKey('?')))
	for _, section := range a.helpModel().Sections {
		if section.ID == "migration-notices" && len(section.Entries) == 2 && a.help != nil {
			raw, err := os.ReadFile(c.path)
			if err != nil || string(raw) != text {
				t.Fatal("config changed")
			}
			return
		}
	}
	t.Fatalf("missing migration help %v", a.snapshot().notices)
}

func TestWheelProbe(t *testing.T) {
	for _, guard := range []string{"", "alternate_on", "mouse_any_flag", "notice", "failed"} {
		a := sceneBoard(t, boardLooks()[0].look)
		reads := 0
		a.probeWheel("/test/private", func(program string, args ...string) (string, bool) {
			reads++
			if program != "tmux" || strings.Join(args, " ") != "-S /test/private list-keys -T root WheelUpPane" {
				t.Fatalf("%s %v", program, args)
			}
			return "bind-key -T root WheelUpPane " + guard + " copy-mode", guard != "failed"
		})
		if reads != 0 {
			t.Fatal("probe ran on input path")
		}
		if guard == "notice" {
			a.say("existing")
		}
		runJobs(t, a, nil)
		if reads != 1 || guard == "notice" && (a.notice == nil || a.notice.text != "existing") || guard != "notice" && (a.notice != nil) != (guard == "") {
			t.Fatalf("%q: %d %+v", guard, reads, a.notice)
		}
	}
}

func TestDiscoveryReview(t *testing.T) {
	digest := strings.Repeat("a", 64)
	doc := `{"version":1,"observedAtMs":42,"truncated":false,"sources":[{"host":"tmux","socket":"/test/private","status":"ok"}],"candidates":[{"host":"tmux","socket":"/test/private","pane":"%2","display":{"title":"Worker"},"adoptable":true,"server":{"pid":1,"start":"a"},"native":{"pid":2,"start":"b"},"expect":"` + digest + `"}]}`
	scan := fakeTMT(t, `test "$*" = "discover --json" || exit 1
echo '`+doc+`'`)
	a := sceneBoard(t, boardLooks()[0].look)
	enter := plainKey(tui.KeyCode{Kind: tui.KeyEnter})
	a.key(plainKey(tui.CharKey('s')))
	a.key(enter)
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if len(runJobs(t, a, scan)) != 1 || a.menu != nil {
		t.Fatal("late scan reopened menu")
	}
	a.key(plainKey(tui.CharKey('s')))
	a.key(enter)
	runJobs(t, a, scan)
	if a.menu == nil || !strings.Contains(a.menu.entries[0].label, "Worker") {
		t.Fatalf("scan %+v %+v", a.menu, a.notice)
	}
	a.key(enter)
	a.key(enter)
	if a.namePrompt == nil {
		t.Fatal("missing name prompt")
	}
	a.paste("worker")
	a.key(enter)
	if a.confirm == nil || len(a.TakeJobs()) != 0 {
		t.Fatalf("binding needs explicit review: prompt=%v notice=%+v confirm=%v", a.namePrompt != nil, a.notice, a.confirm != nil)
	}
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if a.namePrompt == nil || a.namePrompt.custom.String() != "worker" {
		t.Fatal("cancel lost binding draft")
	}
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	a.key(plainKey(tui.CharKey('s')))
	if a.namePrompt == nil || a.namePrompt.custom.String() != "worker" {
		t.Fatal("reopen lost binding draft")
	}
	a.key(enter)
	(&BoardSession{app: a}).Draw(160, 40)
	(&BoardSession{app: a}).Draw(100, 35)
	if a.confirm != nil || a.namePrompt == nil || len(a.TakeJobs()) != 0 {
		t.Fatal("resize must revoke binding review")
	}
	a.key(enter)
	(&BoardSession{app: a}).Draw(100, 35)
	a.key(plainKey(tui.CharKey('y')))
	bind := fakeTMT(t, `test "$*" = "add --expect `+digest+` --socket /test/private --json -- %2 worker" || exit 1
echo '{"version":1,"status":"bound","bound":true,"pane":"%2","id":"`+sceneMember+`","name":"worker","lifetime":"temporary"}'`)
	if len(runJobs(t, a, bind)) != 1 || !a.refreshWanted || a.notice == nil || a.notice.text != "worker bound to %2 · temporary" {
		t.Fatalf("binding %+v", a.notice)
	}
	a.key(plainKey(tui.CharKey('s')))
	if a.menu == nil || len(a.menu.entries) != 3 || a.menu.entries[2].label != "worker bound to %2 · temporary" {
		t.Fatal("missing binding outcome")
	}
	p := discoveredPane{pane: "%2", socket: "/test/private", expect: digest}
	stale := fakeTMT(t, `test "$*" = "add --expect `+digest+` --socket /test/private --identity `+sceneMember+` --save --json -- %2" || exit 1
echo '{"status":"refused","pane":"%2","error":{"code":"STALE","message":"pane changed"}}'
exit 2`)
	if id, got := p.bind(stale, sceneMember, true, true); id != "" || got != "Binding refused: pane changed" {
		t.Fatal(got)
	}
	for _, bad := range []string{strings.Replace(doc, digest, "", 1), strings.Replace(doc, "ok", "offline", 1), strings.Replace(doc, "%2", "%bad", 1)} {
		value, _ := Decode([]byte(bad))
		if _, err := discoveryMenu(value, ""); err == nil {
			t.Fatal("unsafe scan accepted")
		}
	}
}
