package ops

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

// clockLost sets since when Core sees no clock work: its end, or the last
// heartbeat of one that hangs.
func clockLost(document *Object, since int64) *Object {
	if holder, ok := document.Get("holder").(*Object); ok {
		if document.Get("state") == "unconfirmed" {
			holder.Set("heartbeatAtMs", Num(since))
			holder.Set("leaseExpired", true)
		}
	} else if since > 0 {
		document.Set("endedAtMs", Num(since))
	}
	return document
}

// clockGone is a board whose Jobs page has one ready job among others while
// Core reports document; since is the last sign of life of the clock.
func clockGone(t *testing.T, look Look, document *Object, since uint64, waiting int) *boardApp {
	t.Helper()
	a := orchFixtureCase(t, "orchestration-jobs", look)
	clockLost(document, int64(since))
	s := clockState(t, document)
	if s.gone() {
		s.waiting = &waiting
	}
	room := *a.orch.selectedJob().roomID
	a.cron.replace(&boardCron{jobs: cronViews(t, 2, "product", room), readMS: int64(a.nowMS)}, "")
	a.cron.serviceRead(s, nil, a.nowMS)
	return a
}

func TestABoardReadsSinceWhenAClockIsGoneAndHowManyJobsWait(t *testing.T) {
	const ended = clockNow - 330_000
	for _, row := range []struct {
		name            string
		document        *Object
		since           int64
		gone, startable bool
	}{
		{"ended", clockLost(clockDocument("auto", "stopped", "", true, false, ""), ended), ended, true, true},
		{"failed", clockLost(clockDocument("auto", "failed", "", true, false, "x"), ended), ended, true, true},
		{"hangs", clockLost(clockDocument("auto", "unconfirmed", "background", true, false, ""), ended), ended, true, true},
		{"hangs after a stop", clockLost(clockDocument("auto", "unconfirmed", "background", true, true, ""), ended), ended, false, true},
		{"no heartbeat to read", clockDocument("auto", "unconfirmed", "", true, false, ""), 0, true, false},
		{"never ran", clockDocument("auto", "stopped", "", true, false, ""), 0, true, true},
		{"stopped by a person", clockLost(clockDocument("auto", "stopped_by_user", "", true, true, ""), ended), ended, false, true},
		{"not needed", clockLost(clockDocument("auto", "stopped", "", false, false, ""), ended), ended, false, true},
		{"running", clockDocument("auto", "running", "background", true, false, ""), 0, false, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			f := newCronFixture(t)
			f.must(f.add(f.actor(cronUser), cronWorker))
			f.change(func(m *Object) { m.Set("service", row.document) })
			s, err := callClockService(f.core, "board.service", Obj())
			if err != nil || s.goneMS != row.since || s.gone() != row.gone || s.startable() != row.startable || (s.waiting != nil) != row.gone || row.gone && *s.waiting != 1 {
				t.Fatal(err, s)
			}
		})
	}
}

func TestNoPageCallsAJobReadyWhileTheClockIsGone(t *testing.T) {
	for _, look := range boardLooks() {
		running := clockGone(t, look.look, clockDocument("auto", "running", "background", true, false, ""), 0, 0)
		if shown := clockFrame(running, 160, 40); !strings.Contains(shown, "4 ready") || !strings.Contains(shown, "✓ ready") {
			t.Fatal(look.name, shown)
		}
		a := clockGone(t, look.look, clockDocument("auto", "stopped", "", true, false, ""), running.nowMS-330_000, 4)
		for width, header := range map[uint16]string{160: "◆ no clock for 5m · 4 jobs wait · Start", 120: "◆ no clock for 5m · 4 jobs wait · Start", 100: "◆ no clock for 5m", 80: "◆ no clock for 5m"} {
			shown := clockFrame(a, width, 40)
			top, _, _ := strings.Cut(shown, "\n")
			if !strings.Contains(top, header) || strings.Contains(shown, " ready") || !strings.Contains(shown, "○ waiting") {
				t.Fatalf("%s %d: %s", look.name, width, shown)
			}
		}
		// The time goes on while nothing else changes.
		if a.clock.due(a.nowMS+20_000) || !a.clock.due(a.nowMS+60_000) {
			t.Fatal(look.name, "the title's time does not follow the clock")
		}
		// A start that has not reported runs no job yet.
		if a = clockGone(t, look.look, clockDocument("auto", "starting", "", true, false, ""), 0, 4); strings.Contains(clockFrame(a, 80, 40), " ready") {
			t.Fatal(look.name, "a starting clock has ready jobs")
		}
		a = clockGone(t, look.look, clockDocument("auto", "stopped", "", true, false, ""), running.nowMS-330_000, 4)
		// The Timers page says the same and starts it.
		a.openCronList(true)
		if shown := clockFrame(a, 160, 40); !strings.Contains(shown, "no clock for 5m · 4 jobs wait · c starts the clock") || strings.Contains(shown, " ready") {
			t.Fatal(look.name, shown)
		}
		a.key(plainKey(tui.CharKey('c')))
		if shown := clockFrame(a, 160, 40); !strings.Contains(shown, "State: not running · ended 5m ago") || !strings.Contains(shown, "Jobs: 4 jobs wait; a missed one runs once when the clock is back") || !strings.Contains(shown, "it comes back by itself soon") || !strings.Contains(shown, "Start clock") {
			t.Fatal(look.name, shown)
		}
	}
}

// Core replaces a clock that hangs, so the board offers Start and no Stop.
func TestAHungClockOffersStart(t *testing.T) {
	look := boardLooks()[0].look
	now := sceneBoard(t, look).nowMS
	hung := clockGone(t, look, clockDocument("auto", "unconfirmed", "background", true, false, ""), now-120_000, 1)
	if top, _, _ := strings.Cut(clockFrame(hung, 160, 40), "\n"); !strings.Contains(top, "◆ clock silent for 2m · 1 job waits · Start ") {
		t.Fatal(top)
	}
	hung.openCronList(true)
	if shown := clockFrame(hung, 160, 40); !strings.Contains(shown, "c starts the clock") {
		t.Fatal(shown)
	}
	hung.openClock()
	shown := clockFrame(hung, 160, 40)
	if !strings.Contains(shown, "State: hangs · last sign of life 2m ago") || !strings.Contains(shown, "Start replaces it with another clock.") || !strings.Contains(shown, "Start clock") ||
		strings.Contains(shown, "last beat") || strings.Contains(shown, "Stop clock") {
		t.Fatal(shown)
	}
}

// When Core could not replace the clock, its own answer is the next step.
func TestAClockThatCoreCouldNotReplaceShowsCoresNextStep(t *testing.T) {
	look := boardLooks()[0].look
	document := clockDocument("auto", "unconfirmed", "background", true, false, "End that process yourself, then run `tmt service start`.")
	document.Get("lastError").(*Object).Set("code", "SERVICE_CLOCK_HUNG")
	a := clockGone(t, look, document, sceneBoard(t, look).nowMS-120_000, 1)
	if top, _, _ := strings.Cut(clockFrame(a, 160, 40), "\n"); !strings.Contains(top, "◆ clock silent for 2m · 1 job waits ") || strings.Contains(top, "Start") {
		t.Fatal(top)
	}
	a.openClock()
	shown := clockFrame(a, 160, 40)
	if !strings.Contains(shown, "End that process yourself, then run") || !strings.Contains(shown, "pid 812") ||
		!strings.Contains(shown, "Copy command") || strings.Contains(shown, "Start clock") || strings.Contains(shown, "Stop clock") {
		t.Fatal(shown)
	}
	if got := a.cron.service.coreCommand(); got != "tmt service start" {
		t.Fatalf("copies %q", got)
	}
}
