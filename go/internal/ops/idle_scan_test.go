package ops

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Ports of idle_alert/tests.rs scan scenarios over the cron fake Core.

const idleMinute = 60_000

func (f *cronFixture) enableIdle(after string) {
	text := "me='Ben'\nme_id='11111111-1111-4111-8111-111111111111'\n[squad.product.idle_alert]\nenabled = true\nafter = \"" + after + "\"\n"
	if err := os.WriteFile(filepath.Join(f.root, "ops.toml"), []byte(text), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *cronFixture) idleWorker(since int64) {
	f.change(func(m *Object) {
		m.Set("ls", []any{Obj("id", cronWorker, "presence", "active", "pane", "%1", "session", Obj("activity", idleSince(since)))})
	})
}

func (f *cronFixture) scan(watch *IdleWatch, at int64) []*SquadError {
	return watch.Advance(f.core, filepath.Join(f.root, "ops.toml"), at, time.UTC, func() bool { return true })
}

func (f *cronFixture) started() *IdleWatch {
	f.t.Helper()
	watch := NewIdleWatch()
	if warnings := f.scan(watch, idleNow); len(warnings) != 0 {
		f.t.Fatal(warnings)
	}
	return watch
}

func (f *cronFixture) sent() []any {
	notices, _ := Arr(f.model().Get("notices"))
	return notices
}

func (f *cronFixture) calls(command string) int {
	calls, _ := Arr(f.model().Get("calls"))
	count := 0
	for _, call := range calls {
		if firstOf(Path(call, "command")) == command || Path(call, "request", "operation") == command {
			count++
		}
	}
	return count
}

func TestTheFirstLookReadsNothingAndTheNextScanTellsTheLeadOnce(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	f.enableIdle("30m")
	since := int64(idleNow - 45*idleMinute)
	f.idleWorker(since)
	watch := f.started()
	if f.calls("ls") != 0 || len(f.sent()) != 0 {
		t.Fatal("the first look read Core")
	}
	if warnings := f.scan(watch, idleNow+idleMinute); len(warnings) != 0 {
		t.Fatal(warnings)
	}
	notices := f.sent()
	if len(notices) != 1 {
		t.Fatal(Encode(notices))
	}
	input := Path(notices[0], "input")
	body, _ := Str(Path(input, "message"))
	if Encode(Path(input, "recipientIds")) != `["`+cronLead+`"]` || Path(input, "kind") != "announcement" || Path(input, "origin") != "automation" ||
		Path(input, "operationId") != idleOperationID(cronRoomID, cronWorker, cronLead, uint64(since)) || Path(notices[0], "originator") != "anonymous" ||
		len(body) < 50 || body[:len("Idle alert · squad product\nworker has been idle since ")] != "Idle alert · squad product\nworker has been idle since " {
		t.Fatal(Encode(notices[0]))
	}
	if f.calls("ls") != 1 {
		t.Fatal(f.calls("ls"))
	}
	for minute := int64(2); minute < 6; minute++ {
		if warnings := f.scan(watch, idleNow+minute*idleMinute); len(warnings) != 0 {
			t.Fatal(warnings)
		}
	}
	if f.calls("dispatch.create") != 1 || len(f.sent()) != 1 || f.calls("ls") != 5 {
		t.Fatal(f.calls("dispatch.create"), len(f.sent()), f.calls("ls"))
	}
}

func TestARestartedIdleClockAsksAgainAndCoreMakesItANoOp(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	f.enableIdle("30m")
	f.idleWorker(idleNow - 45*idleMinute)
	first := f.started()
	f.scan(first, idleNow+idleMinute)
	restarted := f.started()
	if warnings := f.scan(restarted, idleNow+idleMinute); len(warnings) != 0 || f.calls("dispatch.create") != 2 || len(f.sent()) != 1 {
		t.Fatal(warnings, f.calls("dispatch.create"), len(f.sent()))
	}
}

func TestAFailedIdleDispatchIsReportedAndRetriedWithTheSameOperation(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	f.enableIdle("30m")
	since := int64(idleNow - 45*idleMinute)
	f.idleWorker(since)
	f.change(func(m *Object) { m.Set("noticeFailure", true) })
	watch := f.started()
	if warnings := f.scan(watch, idleNow+idleMinute); len(warnings) != 1 || warnings[0].Code != "DISPATCH_FAILURE" || len(f.sent()) != 0 {
		t.Fatal(warnings)
	}
	f.change(func(m *Object) { m.Set("noticeFailure", false) })
	if warnings := f.scan(watch, idleNow+2*idleMinute); len(warnings) != 0 {
		t.Fatal(warnings)
	}
	if notices := f.sent(); len(notices) != 1 || Path(notices[0], "input", "operationId") != idleOperationID(cronRoomID, cronWorker, cronLead, uint64(since)) {
		t.Fatal(Encode(notices))
	}
}

func TestAnUncertainIdleOutcomeIsRecoveredWithDispatchShowAndNeverDuplicated(t *testing.T) {
	for _, lost := range []any{true, "storage"} {
		f := newCronFixture(t)
		f.enableIdle("30m")
		f.idleWorker(idleNow - 45*idleMinute)
		f.change(func(m *Object) { m.Set("loseAnnouncementResponse", lost) })
		watch := f.started()
		if warnings := f.scan(watch, idleNow+idleMinute); len(warnings) != 0 || f.calls("dispatch.show") != 1 || len(f.sent()) != 1 {
			t.Fatal(lost, warnings, f.calls("dispatch.show"), len(f.sent()))
		}
		f.scan(watch, idleNow+2*idleMinute)
		if f.calls("dispatch.create") != 1 {
			t.Fatal(lost, f.calls("dispatch.create"))
		}
	}
}

func TestASquadWithTheIdleAlertOffCostsNoCoreCall(t *testing.T) {
	f := newCronFixture(t)
	t.Parallel()
	f.idleWorker(idleNow - 3_600_000)
	watch := f.started()
	for minute := int64(1); minute < 4; minute++ {
		if warnings := f.scan(watch, idleNow+minute*idleMinute); len(warnings) != 0 {
			t.Fatal(warnings)
		}
	}
	if calls, _ := Arr(f.model().Get("calls")); len(calls) != 0 {
		t.Fatal(Encode(calls))
	}
}
