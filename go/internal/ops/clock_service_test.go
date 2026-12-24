package ops

import (
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/clistyle"
	"github.com/tmt-ninja/tmt/go/internal/tui"
)

const clockNow = 1_791_600_000_000

// clockDocument is a Core answer: kind is the holder's, empty for none.
func clockDocument(mode, state, kind string, scheduled, stopped bool, fault string) *Object {
	document := Obj("schemaVersion", Num(1), "observedAtMs", Num(clockNow), "mode", mode, "state", state, "scheduled", scheduled,
		"holder", nil, "stoppedAtMs", nil, "lastError", nil)
	if kind != "" {
		document.Set("holder", Obj("kind", kind, "pid", Num(812), "build", "0.2.0-alpha.90", "startedAtMs", Num(clockNow-7_200_000), "heartbeatAtMs", Num(clockNow-5_000)))
	}
	if stopped {
		document.Set("stoppedAtMs", Num(clockNow-180_000))
	}
	if fault != "" {
		document.Set("lastError", Obj("code", "TICK_HOST_UNREACHABLE", "message", fault, "atMs", Num(clockNow-60_000)))
	}
	return document
}

func clockState(t *testing.T, document *Object) *clockService {
	t.Helper()
	s, err := readClockDocument(document)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func clockFrame(a *boardApp, width, height uint16) string {
	b := tui.EmptyBuffer(tui.NewRect(0, 0, width, height))
	a.renderFrame(b)
	lines, _ := encodeFrame(b)
	return strings.Join(lines, "\n")
}

func TestTheHeaderShowsOnlyAClockThatNeedsAttention(t *testing.T) {
	for _, row := range []struct {
		document *Object
		header   string
	}{
		{clockDocument("auto", "running", "background", true, false, ""), ""},
		{clockDocument("auto", "stopped", "", false, false, ""), ""},
		{clockDocument("auto", "stopped", "", true, false, ""), "◆ no clock"},
		{clockDocument("manual", "stopped", "", true, false, ""), "◆ no clock"},
		{clockDocument("auto", "stopped_by_user", "", true, true, ""), "○ clock stopped"},
		{clockDocument("auto", "failed", "", true, false, "No tmux."), "✕ clock failed"},
		{clockDocument("auto", "unconfirmed", "", true, false, ""), "◆ clock unconfirmed"},
		{clockDocument("auto", "starting", "", true, false, ""), "⠹ clock starting"},
	} {
		for _, width := range []uint16{160, 100, 80} {
			for _, look := range boardLooks() {
				a := sceneBoard(t, look.look)
				a.cron.serviceRead(clockState(t, row.document), nil, a.nowMS)
				top, _, _ := strings.Cut(clockFrame(a, width, 30), "\n")
				if row.header == "" && (strings.Contains(top, "clock") || a.clockChipArea != nil) || !strings.Contains(top, row.header) {
					t.Fatalf("%d %s: want %q in %q", width, look.name, row.header, top)
				}
				if !strings.Contains(top, "online") && width > 80 {
					t.Fatalf("%d: the clock hid the online count: %q", width, top)
				}
			}
		}
	}
	// A failed read claims nothing about the clock.
	a := sceneBoard(t, boardLooks()[0].look)
	a.cron.serviceRead(clockState(t, clockDocument("auto", "failed", "", true, false, "x")), nil, a.nowMS)
	a.cron.serviceRead(nil, unavailable("gone"), a.nowMS)
	if top, _, _ := strings.Cut(clockFrame(a, 120, 30), "\n"); strings.Contains(top, "clock") {
		t.Fatal(top)
	}
}

func TestTheClockViewerStopsOnlyAfterOneQuestionAndStartsAgain(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	f.change(func(m *Object) { m.Set("service", clockDocument("auto", "running", "background", true, false, "")) })
	f.enableIdle("30m")
	a := sceneBoard(t, boardLooks()[0].look)
	read := a.cronReadJobs()
	a.Apply(read[0].Run(f.core))
	if f.model().Get("duty") != true || f.calls("service.duty") != 1 || f.calls("tick.status") != 0 || a.cron.cron == nil || a.cron.cron.clock.kind != clockRunning {
		t.Fatal(Encode(f.model().Get("calls")))
	}
	// Later reads only read.
	a.cron.due = true
	a.Apply(a.cronReadJobs()[0].Run(f.core))
	if f.calls("service.duty") != 1 || f.calls("board.service") != 1 {
		t.Fatal("a later read asked for a start")
	}
	key := func(code tui.KeyCode) { a.key(plainKey(code)) }
	open := func() string {
		a.openCronList(true)
		clockFrame(a, 100, 36)
		key(tui.CharKey('c'))
		return clockFrame(a, 100, 36)
	}
	if shown := open(); !strings.Contains(shown, "pid 812 · started 2h ago · last beat 5s ago") || !strings.Contains(shown, "jobs, idle alerts, Digest, workspace snapshots and checks") || !strings.Contains(shown, "Stop clock") || strings.Contains(shown, "cron · all") {
		t.Fatal(shown)
	}
	// Enter keeps the clock: Cancel has the focus.
	key(tui.KeyCode{Kind: tui.KeyEnter})
	if a.confirm != nil || a.cron.list == nil || !a.modalOpen() || len(a.jobs) != 0 {
		t.Fatal("the default action stopped the clock")
	}
	key(tui.CharKey('c'))
	clockFrame(a, 100, 36)
	key(tui.KeyCode{Kind: tui.KeyLeft})
	key(tui.KeyCode{Kind: tui.KeyEnter})
	if len(a.jobs) != 1 || f.calls("service.stop") != 0 {
		t.Fatal("input reached Core")
	}
	// A read that began before the stop must not bring the old state back.
	a.cron.due = true
	stale := a.cronReadJobs()[0].Run(f.core)
	stop := a.jobs[0].Run(f.core)
	a.jobs = nil
	a.Apply(stop)
	a.Apply(stale)
	if f.calls("service.stop") != 1 || a.cron.service.state != "stopped_by_user" || a.notice == nil || !strings.Contains(a.notice.text, "stopped by a person") {
		t.Fatal(a.cron.service, a.notice)
	}
	if shown := open(); !strings.Contains(shown, "Start clock") || strings.Contains(shown, "Stop ends") ||
		!strings.Contains(shown, "Mode: auto, but it stays stopped until somebody starts it") {
		t.Fatal(shown)
	}
	key(tui.KeyCode{Kind: tui.KeyEnter})
	a.Apply(a.jobs[0].Run(f.core))
	if f.calls("service.start") != 1 || a.cron.service.state != "starting" {
		t.Fatal(a.cron.service)
	}
	// A starting clock is read again each second until it reports.
	a.cron.due, a.cron.reading = false, false
	a.nowMS = a.cron.serviceReadMS + 500
	if len(a.cronReadJobs()) != 0 {
		t.Fatal("read again too soon")
	}
	a.nowMS += 500
	f.change(func(m *Object) { m.Set("service", clockDocument("auto", "running", "background", true, false, "")) })
	again := a.cronReadJobs()
	if len(again) != 1 {
		t.Fatal("a starting clock was not read again")
	}
	a.Apply(again[0].Run(f.core))
	if a.cron.service.state != "running" || a.cron.reading {
		t.Fatal(a.cron.service)
	}
}

func TestAnOpenBoardLooksAfterTheClockEachMinute(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	f.change(func(m *Object) { m.Set("service", clockDocument("auto", "running", "background", true, false, "")) })
	a := sceneBoard(t, boardLooks()[0].look)
	a.Apply(a.cronReadJobs()[0].Run(f.core))
	before := f.calls("service.ensure")
	a.nowMS = a.cron.serviceReadMS + clockLookMS - 1
	if len(a.cronReadJobs()) != 0 {
		t.Fatal("looked too soon")
	}
	a.nowMS++
	f.change(func(m *Object) { m.Set("service", clockDocument("auto", "starting", "", true, false, "")) })
	look := a.cronReadJobs()
	if len(look) != 1 || len(a.cronReadJobs()) != 0 {
		t.Fatalf("%d looks", len(look))
	}
	a.Apply(look[0].Run(f.core))
	if f.calls("service.ensure") != before+1 || a.cron.service.state != "starting" || a.cron.reading {
		t.Fatal(Encode(f.model().Get("calls")), a.cron.service)
	}
}

// A program that somebody keeps open may ignore a stop, so waiting for it ends.
func TestAStopIsFollowedOnlyWhileItCanStillHappen(t *testing.T) {
	s := clockState(t, clockDocument("manual", "running", "foreground", true, true, ""))
	at := uint64(s.stoppedMS)
	if !s.settling(at+clockStopWait-1) || s.settling(at+clockStopWait) {
		t.Fatal("the wait for a stop is not bounded")
	}
	lines, start := s.details(at + clockStopWait)
	if !start || !strings.Contains(lines[0], "running, though a person stopped it") {
		t.Fatal(lines, start)
	}
	if lines, _ = s.details(at + 1000); lines[0] != "State: stopping" {
		t.Fatal(lines)
	}
}

func TestAnOlderCoreLeavesTheClockToTheBoard(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	a := sceneBoard(t, boardLooks()[0].look)
	if a.cron.runsClock() {
		t.Fatal("a clock may start before the first read")
	}
	a.Apply(a.cronReadJobs()[0].Run(f.core))
	if !a.cron.runsClock() || a.cron.service != nil || f.calls("tick.status") != 1 || a.cron.cron.clock.kind != clockNone {
		t.Fatal(a.cron.noService, a.cron.service)
	}
	a.cron.due = true
	a.Apply(a.cronReadJobs()[0].Run(f.core))
	if f.calls("board.service") != 0 || f.calls("tick.status") != 2 {
		t.Fatal("asked an older Core again")
	}
}

func TestOnlyAManualBoardRunsTheClock(t *testing.T) {
	for _, row := range []struct {
		document *Object
		runs     bool
	}{
		{clockDocument("auto", "stopped", "", true, false, ""), false},
		{clockDocument("auto", "failed", "", true, false, "x"), false},
		{clockDocument("manual", "stopped", "", true, false, ""), true},
		{clockDocument("manual", "running", "foreground", true, false, ""), true},
		{clockDocument("manual", "running", "background", true, false, ""), false},
		{clockDocument("manual", "starting", "", true, false, ""), false},
		{clockDocument("manual", "stopped_by_user", "", true, true, ""), false},
		{clockDocument("manual", "running", "foreground", true, true, ""), false},
	} {
		s := cronState{}
		s.serviceRead(clockState(t, row.document), nil, 0)
		if s.runsClock() != row.runs {
			t.Fatal(Encode(row.document))
		}
		// One failed read must not end the clock that a board keeps.
		s.serviceRead(nil, unavailable("busy"), 0)
		if s.runsClock() != row.runs {
			t.Fatal("a failed read changed the owner", Encode(row.document))
		}
	}
}

func TestAClockThatIsNoLongerAllowedEndsWithItsChild(t *testing.T) {
	feed := &fakeFeed{}
	loop, spawned := loopFor([]*fakeFeed{feed}, true, false, 9)
	beat := 0
	wait := loop.Wait
	loop.Wait = func() bool { beat++; return wait() }
	loop.Allowed = func() bool { return beat == 3 || beat == 4 }
	spawn := loop.Spawn
	loop.Spawn = func(core *Core, continuous bool) (ClockFeed, *SquadError) {
		if beat != 3 {
			t.Fatalf("spawned at beat %d", beat)
		}
		return spawn(core, continuous)
	}
	if _, err := ServeClock(&Core{}, &Config{path: t.TempDir() + "/ops.toml"}, loop); err != nil || *spawned != 1 || feed.stops != 1 {
		t.Fatal(err, *spawned, feed.stops)
	}
}

// Core's clock runs the one-shot scan each minute; every process forgets what
// the last one sent, and Core keeps it to one alert.
func TestAnIdleScanByCoreAndOneByABoardSendOneAlert(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	f.enableIdle("30m")
	since := int64(idleNow - 45*idleMinute)
	f.idleWorker(since)
	scan := func(at int64) *Object { return IdleScan(f.core, f.root+"/ops.toml", at, time.UTC) }
	for minute := int64(0); minute < 3; minute++ {
		if document := scan(idleNow + minute*idleMinute); document.Get("complete") != true || Encode(document.Get("accepted")) != "1" {
			t.Fatal(Encode(document))
		}
	}
	watch := f.started()
	if warnings := f.scan(watch, idleNow+idleMinute); len(warnings) != 0 || len(f.sent()) != 1 {
		t.Fatal(warnings, Encode(f.sent()))
	}
	if Path(f.sent()[0], "input", "operationId") != idleOperationID(cronRoomID, cronWorker, cronLead, uint64(since)) {
		t.Fatal(Encode(f.sent()))
	}
	f.change(func(m *Object) { m.Set("noticeFailure", true).Set("announcements", Obj()) })
	if document := scan(idleNow); document.Get("complete") != false || !strings.Contains(Encode(document), "DISPATCH_FAILURE") {
		t.Fatal(Encode(document))
	}
	command, err := cronGrammar().Parse([]string{"idle-scan"})
	if err != nil || command.Sub.Command.Spec.Name != "idle-scan" {
		t.Fatal(err)
	}
}

func TestASavedIdleAlertTellsCoreAboutItsDuty(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	if notice := idleDutyNotice(f.core, true); notice != "" {
		t.Fatal("an older Core is not a failure", notice)
	}
	f.change(func(m *Object) { m.Set("service", clockDocument("auto", "running", "background", true, false, "")) })
	f.enableIdle("30m")
	config, err := LoadBoardConfig(f.core.BoardAPI())
	if err != nil {
		t.Fatal(err)
	}
	for _, enabled := range []bool{false, true} {
		if err := saveIdleAlert(config, "product", enabled, "30m"); err != nil {
			t.Fatal(err)
		}
		if notice := idleDutyNotice(f.core, config.idleDuty()); notice != "" || f.model().Get("duty") != enabled {
			t.Fatal(notice, f.model().Get("duty"))
		}
	}
	f.change(func(m *Object) { m.Set("failOperation", "service.duty") })
	if notice := idleDutyNotice(f.core, true); !strings.Contains(notice, "was not told") {
		t.Fatal(notice)
	}
}

func TestAClockChipReadsWithoutColourAndOpensItsDetails(t *testing.T) {
	a := sceneBoard(t, Look{Theme: boardLooks()[0].look.Theme, Depth: clistyle.NoColor})
	a.asciiGlyphs = true
	a.cron.serviceRead(clockState(t, clockDocument("auto", "failed", "", true, false, "The background clock did not find tmux.")), nil, a.nowMS)
	if top, _, _ := strings.Cut(clockFrame(a, 80, 24), "\n"); !strings.Contains(top, "x clock failed") {
		t.Fatal(top)
	}
	at := a.clockChipArea
	if at == nil {
		t.Fatal("no chip")
	}
	a.mouse(tui.MouseEvent{Kind: tui.MouseDown, Button: tui.MouseLeft, Column: at.X, Row: at.Y})
	if shown := clockFrame(a, 80, 24); a.confirm == nil || !strings.Contains(shown, "did not find tmux") || !strings.Contains(shown, "it tries again when tmt is next used") || !strings.Contains(shown, "Start clock") {
		t.Fatal(shown)
	}
}
