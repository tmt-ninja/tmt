package digesthistory

import (
	"database/sql"
	"strconv"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestTimerCrashAfterClaim(t *testing.T) {
	ctx, root := t.Context(), t.TempDir()
	open := func() *Store {
		s, err := Open(ctx, root, true)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	// Only the claim is committed when the process dies before dispatch.
	const minute = 120000
	result := core.TimerResult{RuleID: "report", TriggerID: "120000", Check: "none"}
	func() {
		defer func() {
			if recover() != "crash" {
				t.Fatal("claim did not reach dispatch")
			}
		}()
		_ = s.RunTimer(ctx, "seat", "team", minute, result, func() (core.TimerResult, error) { panic("crash") })
	}()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = open()
	defer s.Close()
	sent := 0
	if err := s.RunTimer(ctx, "seat", "team", minute, result, func() (core.TimerResult, error) {
		sent++
		return result, nil
	}); err != nil {
		t.Fatal(err)
	}
	var reason string
	if err := s.db.QueryRow("SELECT json_extract(result,'$.reason') FROM timer_runs").Scan(&reason); err != nil || sent != 0 || reason != "interrupted" {
		t.Fatalf("sent %d reason %q err %v", sent, reason, err)
	}
	if err := s.Maintain(ctx, minute+retention+1); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM timer_runs").Scan(&count); err != nil || count != 0 {
		t.Fatalf("expired rows %d err %v", count, err)
	}
}

func TestTimerClaimKey(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, tc := range []struct {
		seat, team, rule string
		minute           uint64
		wantRun          bool
	}{
		{"a", "core", "report", 60000, true},
		{"a", "core", "report", 60000, false},
		{"b", "core", "report", 60000, true},
		{"a", "ops", "report", 60000, true},
		{"a", "core", "other", 60000, true},
		{"a", "core", "report", 120000, true},
	} {
		ran := false
		result := core.TimerResult{RuleID: tc.rule, TriggerID: strconv.FormatUint(tc.minute, 10), Check: "none"}
		err := s.RunTimer(ctx, tc.seat, tc.team, tc.minute, result, func() (core.TimerResult, error) {
			ran = true
			result.Reason = "observe"
			return result, nil
		})
		if err != nil || ran != tc.wantRun {
			t.Fatalf("claim %+v ran=%t err=%v", tc, ran, err)
		}
	}
}

func TestTimerResultsAndBudget(t *testing.T) {
	ctx := t.Context()
	s, err := Open(ctx, t.TempDir(), true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, id := range []string{"60000", "120000"} {
		minute := uint64(60000)
		if id == "120000" {
			minute *= 2
		}
		r := core.TimerResult{RuleID: "report", TriggerID: id, Check: "script"}
		if err := s.RunTimer(ctx, "seat", "team", minute, r, func() (core.TimerResult, error) { r.Reason = "script_unapproved"; return r, nil }); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.write(ctx, func(c *sql.Conn) error { return prune(ctx, c, 120000, 260, pageBudget) }); err != nil {
		t.Fatal(err)
	}
	var line string
	var count int
	if err := s.db.QueryRow("SELECT count(*),max(result) FROM timer_runs").Scan(&count, &line); err != nil || count != 1 || line != `{"ruleId":"report","triggerId":"120000","check":"script","sent":false,"reason":"script_unapproved"}` {
		t.Fatalf("history %d %s %v", count, line, err)
	}
}
