package ops

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// homeTMT answers the reads a home load makes: one squad with one member.
func homeTMT(t *testing.T) *Core {
	t.Helper()
	root := t.TempDir()
	room := `{"id":"` + sceneRoom + `","name":"squad-product","revision":2,"retired":false,"memberIds":["` + sceneMember + `"]}`
	identity := `{"id":"` + sceneMember + `","name":"worker","lifetime":"saved","presence":"active","state":"working"}`
	return fakeTMT(t, `case "$1" in
room) printf '%s\n' '{"rooms":[`+room+`]}' ;;
config) printf '%s\n' '{"paths":{"global":"`+filepath.Join(root, "config.toml")+`"}}' ;;
ls) printf '%s\n' '{"identities":[`+identity+`]}' ;;
api) input=$(cat)
  case "$input" in
  *rooms.roster*) printf '%s\n' '{"room":`+room+`,"members":[{"id":"`+sceneMember+`","name":"worker","lifetime":"saved","status":null,"metadata":{}}]}' ;;
  *user.identity*) printf '%s\n' '{"identityId":"33333333-3333-4333-8333-333333333333","name":"Owner"}' ;;
  *board.config*) printf '%s\n' '{"paths":{"global":"`+filepath.Join(root, "config.toml")+`"}}' ;;
  *) printf '%s\n' '{}' ;;
  esac ;;
*) exit 9 ;;
esac`)
}

func TestReloadReadsTheHomeIntoTheWorkspaceAndTheFirstFrameShowsIt(t *testing.T) {
	core := homeTMT(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	board, err := OpenBoard(core, BoardOptions{})
	if err != nil {
		t.Fatal(err)
	}
	board.Draw(120, 30) // the opening frame before any read
	job, ok := board.Reload()
	if !ok {
		t.Fatal("the first reload is due")
	}
	if _, again := board.Reload(); again {
		t.Fatal("a second reload waits for the first")
	}
	board.Apply(job.Run(core))
	if board.app.err != nil {
		t.Fatalf("load failed: %s", *board.app.err)
	}
	snapshot := board.app.snapshot()
	if snapshot == nil || len(snapshot.Roster.Squads) != 1 {
		t.Fatalf("snapshot = %+v", snapshot)
	}
	squad := snapshot.Roster.Squads[0]
	if squad.Name != "product" || squad.Observation != ObservationComplete || len(squad.Members) != 1 || squad.Members[0] != sceneMember {
		t.Fatalf("squad = %+v", squad)
	}
	if member := snapshot.Roster.Members[sceneMember]; member == nil || member.Presence == nil || !*member.Presence {
		t.Fatalf("member = %+v", member)
	}
	if board.app.view.me == nil || *board.app.view.me != "Owner" {
		t.Fatalf("me = %v", board.app.view.me)
	}
	frame := board.Draw(120, 30)
	if !bufferContains(frame, "Common pool") || !bufferContains(frame, "product") || bufferContains(frame, "worker") {
		t.Fatal("the frame lists the pool and the squad, collapsed")
	}
	for _, code := range []tui.KeyCode{{Kind: tui.KeyDown}, {Kind: tui.KeyRight}} {
		board.Input(tui.KeyInputEvent(code, tui.KeyModNone))
		board.Draw(120, 30)
	}
	if frame = board.Draw(120, 30); !bufferContains(frame, "worker") {
		t.Fatal("expanding the squad shows its member")
	}
	if _, ok := board.Reload(); !ok {
		t.Fatal("the next reload is due once the first landed")
	}
}

func bufferContains(buffer *tui.Buffer, text string) bool {
	width := int(buffer.Area.Width)
	for y := 0; y < int(buffer.Area.Height); y++ {
		line := ""
		for x := 0; x < width; x++ {
			line += buffer.Content[y*width+x].Symbol
		}
		if strings.Contains(line, text) {
			return true
		}
	}
	return false
}

func OpenBoard(core *Core, options BoardOptions) (*BoardSession, *SquadError) {
	launch, err := AdmitBoard(core, options)
	if err != nil {
		return nil, err
	}
	return launch.Configure(core, spawnDetached)
}

func TestScopedSearchOwnsKeysAndCommitsTheMatchingMember(t *testing.T) {
	core := homeTMT(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	board, err := OpenBoard(core, BoardOptions{Squads: []string{"product"}})
	if err != nil {
		t.Fatal(err)
	}
	job, _ := board.Reload()
	board.Apply(job.Run(core))
	press := func(code tui.KeyCode) { board.Input(tui.KeyInputEvent(code, 0)); board.Draw(200, 50) }
	if selected := board.app.workspace.Selected; selected == nil || selected.Room != sceneRoom {
		t.Fatalf("initial scoped selection %+v", selected)
	}
	press(tui.KeyCode{Kind: tui.KeyHome})
	press(tui.KeyCode{Kind: tui.KeyRight})
	for _, c := range "/Worker" {
		press(tui.CharKey(c))
	}
	if frame := board.Draw(200, 50); !bufferContains(frame, "Worker▏") || !bufferContains(frame, "⏎ done · Esc clear") {
		t.Fatal("search editor did not own the displayed query")
	}
	press(tui.KeyCode{Kind: tui.KeyEnter})
	a := board.app
	if a.searching || a.workspace.Query != "Worker" || !bufferContains(board.Draw(200, 50), "1 of 1") {
		t.Fatalf("searching=%v query=%q selected=%+v", a.searching, a.workspace.Query, a.workspace.Selected)
	}
	press(tui.KeyCode{Kind: tui.KeyEnd})
	if selected := a.workspace.Selected; selected == nil || selected.Identity != sceneMember || a.traceOwner() != "List" {
		t.Fatalf("End selected %+v owner %s", selected, a.traceOwner())
	}
	press(tui.KeyCode{Kind: tui.KeyEsc})
	if a.workspace.Query != "" || !a.selectionVisible() || len(a.workspace.Visibility.Scope) != 1 {
		t.Fatal("clearing hid the selected member")
	}
	press(tui.CharKey('/'))
	board.Input(tui.Event{Kind: tui.EventPaste, Paste: "q\nM"})
	board.Input(tui.Event{Kind: tui.EventPaste, Paste: strings.Repeat("x", 4096)})
	if a.workspace.Query != "q M" || a.quit {
		t.Fatalf("paste changed search or ran a command: %q", a.workspace.Query)
	}
}

func TestScopedSearchCommittedBeforeRosterSelectsAMatch(t *testing.T) {
	core := homeTMT(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	board, err := OpenBoard(core, BoardOptions{Squads: []string{"product"}})
	if err != nil {
		t.Fatal(err)
	}
	job, _ := board.Reload()
	board.Draw(160, 50)
	typeText(board.app, "/worker")
	pressKey(board.app, tui.KeyEnter, 0)
	board.Apply(job.Run(core))
	if !bufferContains(board.Draw(160, 50), "1 of 1") || board.app.workspace.Selected == nil || board.app.workspace.Selected.Identity != sceneMember {
		t.Fatalf("query %q selected %+v", board.app.workspace.Query, board.app.workspace.Selected)
	}
}

func TestSearchCountTracksSelectedMatch(t *testing.T) {
	app := sceneBoard(t, boardLooks()[0].look)
	roster := &app.snapshot().Roster
	const second = "22222222-3333-4333-8333-222222222222"
	roster.Members[second] = &OpsMember{ID: second, Name: "worker-two"}
	roster.Squads[0].Members = append(roster.Squads[0].Members, second)
	typeText(app, "/worker")
	pressKey(app, tui.KeyEnter, 0)
	pressKey(app, tui.KeyEnd, 0)
	frame := tui.EmptyBuffer(tui.NewRect(0, 0, 160, 50))
	app.renderFrame(frame)
	if !bufferContains(frame, "2 of 2") {
		t.Fatalf("selected %+v", app.workspace.Selected)
	}
}

func TestManualRefreshAdoptsBindingsWhileHelpIsOpen(t *testing.T) {
	core := homeTMT(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	board, err := OpenBoard(core, BoardOptions{Squads: []string{"product"}})
	if err != nil {
		t.Fatal(err)
	}
	job, _ := board.Reload()
	board.Apply(job.Run(core))
	if !bufferContains(board.Draw(100, 24), "room product") {
		t.Fatal("missing scoped room")
	}
	app := board.app
	if err := os.WriteFile(app.snapshot().ConfigPath, []byte("[board]\nrefresh = \"off\"\n[bind]\n0 = \"help\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.key(tui.NewKeyEvent(tui.CharKey('r'), tui.KeyModControl))
	if !board.WantsReload() {
		t.Fatal("no refresh")
	}
	job, _ = board.Reload()
	typeText(app, "?")
	board.Draw(100, 24)
	board.Apply(job.Run(core))
	if board.Refresh() != nil || !bufferContains(board.Draw(100, 24), "show the keys that work here") {
		t.Fatal("missing refreshed help")
	}
	pressKey(app, tui.KeyEsc, 0)
	typeText(app, "0")
	if app.help == nil {
		t.Fatal("new help key not active")
	}
	pressKey(app, tui.KeyEsc, 0)
	typeText(app, "/worker")
	pressKey(app, tui.KeyEnter, 0)
	job, _ = board.Reload()
	board.Apply(job.Run(core))
	if app.workspace.Selected == nil || app.workspace.Selected.Identity != sceneMember || !bufferContains(board.Draw(160, 50), "1 of 1") {
		t.Fatal("refresh lost the selected search result")
	}
}

func TestScopedWorkspaceOpensSettingsAndCreateThroughBindings(t *testing.T) {
	core := homeTMT(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	board, err := OpenBoard(core, BoardOptions{Squads: []string{"product"}})
	if err != nil {
		t.Fatal(err)
	}
	job, _ := board.Reload()
	board.Apply(job.Run(core))
	board.Draw(170, 50)
	board.Input(tui.KeyInputEvent(tui.CharKey(','), 0))
	frame := board.Draw(170, 50)
	if !board.OverlayOpen() || !bufferContains(frame, "Squad settings      product") {
		t.Fatal("comma must open the settings rows for the selected squad")
	}
	pressKey(board.app, tui.KeyEnd, 0)
	board.Draw(170, 50)
	pressKey(board.app, tui.KeyEnter, 0)
	runJobs(t, board.app, core)
	frame = board.Draw(170, 50)
	if !bufferContains(frame, "Space toggle") || !bufferContains(frame, "Squad product · idle_alert.enabled") {
		t.Fatal("squad settings did not open on the idle alert")
	}
	typeText(board.app, " ")
	raw, readErr := os.ReadFile(board.app.snapshot().ConfigPath)
	if readErr != nil || !strings.Contains(string(raw), "[squad.product.idle_alert]") {
		t.Fatalf("toggle %s, %v", raw, readErr)
	}
	pressKey(board.app, tui.KeyEsc, 0)
	frame = board.Draw(170, 50)
	if board.app.settings != nil || !bufferContains(frame, "Tab help") || !bufferContains(frame, "› Squad settings") {
		t.Fatal("Esc did not return to workspace settings")
	}
	board.Input(tui.KeyInputEvent(tui.KeyCode{Kind: tui.KeyEsc}, 0))
	board.Input(tui.KeyInputEvent(tui.CharKey('N'), 0))
	if !bufferContains(board.Draw(170, 50), "Squad name") {
		t.Fatal("create-squad binding did not open the reviewed form")
	}
}

func TestMemberSessionRequiresVisibleReviewAndSameObservation(t *testing.T) {
	a := sessionScene(t, "session-loading", boardLooks()[0].look)
	a.modal, a.memberSession = false, nil
	a.openMemberSession()
	core := fakeTMT(t, `printf '%s\n' '{"identity":"worker","launch":null}'`)
	runJobs(t, a, core)
	s := a.memberSession
	if s == nil || s.loaded == nil {
		t.Fatal("missing public observation")
	}
	draw := func(w, h uint16) { area := tui.NewRect(0, 0, w, h); a.renderMemberSession(tui.EmptyBuffer(area), area) }
	input := func(keys ...tui.KeyCodeKind) {
		for _, key := range keys {
			a.key(plainKey(tui.KeyCode{Kind: key}))
		}
	}
	draw(140, 40)
	input(tui.KeyDown, tui.KeyEnter)
	if s.confirmation == nil || s.confirmation.move {
		t.Fatal("expected resume review")
	}
	draw(28, 9)
	input(tui.KeyEnd, tui.KeyEnter)
	if a.quit || s.readable {
		t.Fatal("clipped confirmation was actionable")
	}
	draw(140, 40)
	if !s.readable {
		t.Fatal("review did not become readable")
	}
	a.references.agents = nil
	input(tui.KeyEnd, tui.KeyEnter)
	if a.quit || a.handoff != nil || s.confirmation != nil || s.loadFailed == nil {
		t.Fatal("stale review allowed handoff")
	}
}

func TestBoardSendNowConsumesPaintedRequestOnce(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.view.me = ptr("Owner")
	footer := tui.NewRect(0, 0, 80, 1)
	paint := func() { a.paintSendNowChip(tui.EmptyBuffer(footer), footer, []string{"req-1"}, "worker") }
	paint()
	if a.conversation.sendNowHit == nil {
		t.Fatal("Send now not painted")
	}
	key := tui.NewKeyEvent(tui.CharKey('s'), tui.KeyModControl)
	a.key(key)
	paint()
	a.key(key)
	if len(a.jobs) != 1 || a.conversation.sendNowHit != nil {
		t.Fatal("duplicate send allowed")
	}
	core := fakeTMT(t, `[ "$*" = "send-now req-1 --identity Owner --json" ] || exit 2
printf '%s\n' '{"error":{"code":"REFUSED","message":"Rejected by Core"}}'
exit 1`)
	runJobs(t, a, core)
	if a.conversation.sendNowPending || a.notice == nil || a.notice.text != "Rejected by Core" {
		t.Fatal("missing Core refusal", a.notice)
	}
	paint()
	if a.conversation.sendNowHit == nil {
		t.Fatal("retry unavailable after refusal")
	}
}

func TestActivityPeopleRangeClick(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.orch = newOrchState(0)
	a.snapshot().Preferences.LiveWindow = ActivityHour
	a.syncChartRange()
	a.key(plainKey(tui.CharKey('2')))
	draw := func() string { return screenOf(a, 160, 36) }
	open := func() {
		t.Helper()
		for y, line := range strings.Split(draw(), "\n") {
			if strings.Contains(line, "Range  1h ▾") && strings.Contains(line, "[ ] pages") {
				clickAt(a, tui.NewRect(uint16(strings.Index(line, "1h ▾")), uint16(y), 1, 1))
				if s := draw(); !strings.Contains(s, "┌ Range ") || !strings.Contains(s, "1h  ✓") || !strings.Contains(s, "30m") {
					t.Fatalf("missing current range in menu:\n%s", s)
				}
				return
			}
		}
		t.Fatalf("no range alongside navigation:\n%s", draw())
	}
	open()
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	if a.menu != nil || a.liveWindowLabel() != "1h" {
		t.Fatal("Escape must dismiss without applying")
	}
	open()
	clickAt(a, a.menu.surface.state.frame.List.Geometry[3].Visible)
	if s := draw(); a.menu != nil || a.liveWindowLabel() != "30m" || !strings.Contains(s, "Range  30m ▾") {
		t.Fatalf("global range did not follow the selection:\n%s", s)
	}
}

func TestActivityWindowAndEstimateUseTheSelectedData(t *testing.T) {
	a := sceneBoard(t, boardLooks()[0].look)
	a.snapshot().Preferences.LiveWindow, _ = parseLiveWindow("1d")
	a.syncChartRange()
	a.tab = TabActivity
	a.labels = labelsFromDocument("digest", digestRowsDocument(t, a, true), false)
	a.openEstimateBasis()
	evidence := a.orch.jobText
	if evidence == nil || !strings.Contains(evidence.text, "worker") || !strings.Contains(evidence.text, "gpt-6-sol") || len(evidence.sources) != 2 || evidence.sources[1] != "https://example.test/openai-pricing" {
		t.Fatalf("missing held evidence %+v", evidence)
	}
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyEsc}))
	a.orchControl(orchControl{kind: controlDigestWindow})
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyDown}))
	a.key(plainKey(tui.KeyCode{Kind: tui.KeyEnter}))
	if a.digestWindow != DigestWeek || a.activityData.selected != -1 || a.menu != nil {
		t.Fatal("window choice did not reset selection")
	}
}

// Every clock time on the board is that of the person's computer.
func TestBoardShowsTheTimeOfItsComputer(t *testing.T) {
	core := homeTMT(t)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	board, err := OpenBoard(core, BoardOptions{Squads: []string{"product"}})
	if err != nil {
		t.Fatal(err)
	}
	if zone := board.app.zone(); zone != time.Local {
		t.Fatalf("the board reads its times in %v", zone)
	}
}
