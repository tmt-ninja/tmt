package ops

import (
	"testing"
	"time"
)

// Ports of cron_clock/tests.rs for the clock loop.

type fakeFeed struct {
	reports []*Object
	ended   bool
	endErr  *SquadError
	stopErr *SquadError
	stops   int
}

func (f *fakeFeed) Take() (*Object, bool, *SquadError) {
	var report *Object
	if len(f.reports) > 0 {
		report, f.reports = f.reports[0], f.reports[1:]
	}
	ended := f.ended && len(f.reports) == 0
	return report, ended, f.endErr
}

func (f *fakeFeed) Stop() *SquadError { f.stops++; return f.stopErr }

func tickReport(accepted uint64) *Object {
	return Obj("action", "tick", "accepted", Num(accepted), "complete", true, "warnings", []any{})
}

func loopFor(feeds []*fakeFeed, continuous, foreground bool, beats int) (ClockLoop, *int) {
	spawned := 0
	return ClockLoop{
		Foreground: foreground, Continuous: continuous, Zone: time.UTC,
		Cancelled: func() bool { return false },
		Now:       func() int64 { return 1_791_600_000_000 },
		Wait:      func() bool { beats--; return beats > 0 },
		Spawn: func(*Core, bool) (ClockFeed, *SquadError) {
			if spawned >= len(feeds) {
				return nil, newError("TICK_CLOCK_RUNNING", "Another clock runs.")
			}
			spawned++
			return feeds[spawned-1], nil
		},
	}, &spawned
}

func TestATickEndsWithCoresReportAndJoinsItsChild(t *testing.T) {
	feed := &fakeFeed{reports: []*Object{tickReport(2)}, ended: true}
	loop, spawned := loopFor([]*fakeFeed{feed}, false, true, 5)
	document, err := ServeClock(&Core{}, &Config{}, loop)
	if err != nil || document.Get("action") != "tick" || Encode(document.Get("accepted")) != "2" || *spawned != 1 || feed.stops != 1 {
		t.Fatalf("%v %v spawned=%d stops=%d", document, err, *spawned, feed.stops)
	}
}

func TestUIClockRefusalIsVisibleButUnconfirmedCleanupNeverBecomesSuccess(t *testing.T) {
	last := tickReport(0)
	if err := clockResult(last, newError("TICK_CLOCK_RUNNING", "Another clock runs."), false); err != nil {
		t.Fatal(err)
	}
	warnings, _ := last.Get("warnings").([]any)
	if last.Get("complete") != false || len(warnings) != 1 || Path(warnings[0], "error", "code") != "TICK_CLOCK_RUNNING" {
		t.Fatalf("%v", last)
	}
	before := Encode(last)
	if err := clockResult(last, ClockCleanupUnconfirmed("x"), false); err == nil || Encode(last) != before {
		t.Fatalf("cleanup unconfirmed became %v, %v", err, last)
	}
	if err := clockResult(tickReport(0), newError("TICK_CLOCK_RUNNING", "x"), true); err == nil {
		t.Fatal("a foreground refusal is the command's failure")
	}
	for range 40 {
		_ = clockResult(last, newError("TICK_CLOCK_RUNNING", "x"), false)
	}
	if warnings, _ := last.Get("warnings").([]any); len(warnings) != 32 {
		t.Fatalf("warnings are bounded: %d", len(warnings))
	}
}

func TestContinuousClockRestartIsMinuteAlignedAndBackoffIsBounded(t *testing.T) {
	at := int64(1_791_600_012_345)
	restart := clockRestart{}
	for _, minutes := range []int64{1, 2, 4, 5, 5, 5} {
		restart.ended(at)
		if restart.afterMS != (at/60_000+minutes)*60_000 {
			t.Fatalf("after %d minutes: %d", minutes, restart.afterMS)
		}
	}
	restart.failures = 0
	restart.ended(at)
	if restart.afterMS != (at/60_000+1)*60_000 {
		t.Fatal("a report resets the backoff")
	}
}

func TestAContinuousUIClockKeepsServingAfterARefusal(t *testing.T) {
	loop, spawned := loopFor(nil, true, false, 3)
	document, err := ServeClock(&Core{}, &Config{path: t.TempDir() + "/ops.toml"}, loop)
	warnings, _ := document.Get("warnings").([]any)
	if err != nil || document.Get("action") != "run" || document.Get("complete") != false || len(warnings) != 1 || *spawned != 0 {
		t.Fatalf("%v %v", document, err)
	}
}

// An upgrade that changes the store ends the running clock, and messages must
// not wait for the next minute. Every other end keeps the minute boundary.
func TestAClockThatAnUpgradeEndedStartsAgainAtOnce(t *testing.T) {
	for code, want := range map[string]int{"TICK_SCHEMA_CHANGED": 2, "SQUAD_CRON_CLOCK_FAILED": 1} {
		feeds := []*fakeFeed{{ended: true, endErr: newError(code, "x")}, {}}
		loop, spawned := loopFor(feeds, true, false, 4)
		document, err := ServeClock(&Core{}, &Config{path: t.TempDir() + "/ops.toml"}, loop)
		if err != nil || *spawned != want || feeds[0].stops != 1 || (document.Get("complete") == true) != (want == 2) {
			t.Errorf("%s: %d clocks, %v, %v", code, *spawned, document, err)
		}
	}
}

// A tmt that stays too old for the store ends each clock this way.
func TestAnUpgradeStartsOneClockAtOnceUntilOneReports(t *testing.T) {
	ended := func(reports ...*Object) *fakeFeed {
		return &fakeFeed{reports: reports, ended: true, endErr: newError(clockUpgraded, "x")}
	}
	for name, row := range map[string]struct {
		feeds []*fakeFeed
		want  int
	}{
		"none reports": {[]*fakeFeed{ended(), ended(), ended(), {}}, 2},
		"one reports":  {[]*fakeFeed{ended(), ended(tickReport(1)), {}}, 3},
	} {
		loop, spawned := loopFor(row.feeds, true, false, 6)
		if _, err := ServeClock(&Core{}, &Config{path: t.TempDir() + "/ops.toml"}, loop); err != nil || *spawned != row.want {
			t.Errorf("%s: %d clocks, %v", name, *spawned, err)
		}
	}
}

func TestClockProjectionNamesEachUnconfirmedJob(t *testing.T) {
	value, _ := Decode([]byte(`{"schemaVersion":1,"complete":false,"jobs":{"accepted":1,"failures":[{"code":"TICK_SLOT_UNCONFIRMED","jobId":"c1","slotMs":60000,"operationId":"op"}]}}`))
	report, err := ClockProjection(value)
	if err != nil || report.Get("complete") != false || Encode(report.Get("accepted")) != "1" {
		t.Fatalf("%v %v", report, err)
	}
	want := `Job "c1" at slot 60000 was not confirmed (operation "op"). Inspect its retained evidence before another send.`
	if got := Path(report, "warnings"); Encode(Path(got.([]any)[0], "error", "message")) != Encode(want) {
		t.Fatalf("%v", got)
	}
	refused, _ := Decode([]byte(`{"error":{"code":"TICK_CLOCK_RUNNING","message":"m"}}`))
	if _, err := ClockProjection(refused); err == nil || err.Code != "TICK_CLOCK_RUNNING" {
		t.Fatalf("%v", err)
	}
	if _, err := ClockProjection(Obj("schemaVersion", Num(2))); err == nil || err.Code != "SQUAD_CRON_CLOCK_FAILED" {
		t.Fatalf("%v", err)
	}
}

// A board holds the clock's Core work back until it is ready: no child
// starts while Ready reports false, and the first ready beat starts one.
func TestAHeldClockStartsItsChildOnlyOnceReady(t *testing.T) {
	feed := &fakeFeed{reports: []*Object{tickReport(1)}}
	loop, spawned := loopFor([]*fakeFeed{feed}, true, false, 6)
	beat, startedAt := 0, 0
	wait := loop.Wait
	loop.Wait = func() bool { beat++; return wait() }
	loop.Ready = func() bool { return beat >= 3 }
	spawn := loop.Spawn
	loop.Spawn = func(core *Core, continuous bool) (ClockFeed, *SquadError) {
		startedAt = beat
		return spawn(core, continuous)
	}
	_, err := ServeClock(&Core{}, &Config{path: t.TempDir() + "/ops.toml"}, loop)
	if err != nil || *spawned != 1 || startedAt != 3 || feed.stops != 1 {
		t.Fatalf("err=%v spawned=%d startedAt=%d stops=%d", err, *spawned, startedAt, feed.stops)
	}
}

// A clock that crashed can leave a child behind. The board says so, and offers
// a clock again: Core's lock refuses a second one.
func TestABoardOffersAClockAgainAfterAnUnconfirmedCleanup(t *testing.T) {
	crashed := &fakeFeed{ended: true, endErr: newError("SQUAD_CRON_CLOCK_FAILED", "It ended."), stopErr: ClockCleanupUnconfirmed("a child stays")}
	next := &fakeFeed{reports: []*Object{tickReport(1)}}
	loop, spawned := loopFor([]*fakeFeed{crashed, next}, true, false, 6)
	now := int64(1_791_600_000_000)
	loop.Now = func() int64 { now += 60_000; return now }
	document, err := ServeClock(&Core{}, &Config{path: t.TempDir() + "/ops.toml"}, loop)
	if err != nil || *spawned != 2 || next.stops != 1 {
		t.Fatalf("%v %v spawned=%d", document, err, *spawned)
	}
	foreground, spawned := loopFor([]*fakeFeed{{ended: true, stopErr: ClockCleanupUnconfirmed("a child stays")}}, true, true, 6)
	if _, err := ServeClock(&Core{}, &Config{}, foreground); err == nil || err.Code != "SQUAD_CRON_CLOCK_CLEANUP_UNCONFIRMED" || *spawned != 1 {
		t.Fatalf("a foreground clock = %v, spawned %d", err, *spawned)
	}
}
