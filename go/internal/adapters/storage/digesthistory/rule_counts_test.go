package digesthistory

import (
	"context"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestTeamRuleCounts(t *testing.T) {
	ctx, root := t.Context(), t.TempDir()
	const now = 40 * dayMillis
	read := func() TeamCounts {
		t.Helper()
		out, err := ReadRuleCounts(ctx, root, "a", []RuleCounts{{ID: "poll", Kind: "hook", Revision: 3}, {ID: "report", Kind: "timer", Revision: 2}}, now)
		if err != nil || out.From != now-dayMillis || out.Through != now || len(out.Items) != 2 {
			t.Fatalf("%+v %v", out, err)
		}
		return out
	}
	if got := read(); got.Items[0].Matches != nil || got.Items[1].Run != nil {
		t.Fatal(got)
	}
	if _, err := os.Stat(filepath.Join(root, "digest")); !os.IsNotExist(err) {
		t.Fatal("read created history")
	}
	record := func(team, seat, event string, at uint64) {
		if err := RecordPolling(ctx, root, []string{team + "/poll"}, seat, "codex", event, at); err != nil {
			t.Fatal(err)
		}
	}
	record("a", "private-one", "first", now-dayMillis)
	record("a", "private-one", "first", now-dayMillis)
	record("a", "private-one", "second", now)
	record("b", "private-two", "other", now)
	record("a", "private-two", "old", now-dayMillis-1)
	record("a", "private-two", "future", now+1)
	if got := read().Items[0]; got.Matches != nil || got.MatchingSeats != nil || got.LastRun != nil {
		t.Fatal("singleton exposed")
	}
	record("a", "private-two", "third", now)
	expired, cancel := context.WithCancel(ctx)
	cancel()
	if partial, err := ReadRuleCounts(expired, root, "a", []RuleCounts{{ID: "poll", Kind: "hook"}}, now); err == nil || len(partial.Items) != 0 || strings.Contains(err.Error(), root) {
		t.Fatalf("cancelled read leaked results or store path: %+v %v", partial, err)
	}
	s, err := Open(ctx, root, true)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	run := func(team, reason string, at uint64) {
		v := core.TimerResult{RuleID: "report", TriggerID: strconv.FormatUint(at, 10), Check: "script", Reason: reason, Sent: reason == "queued"}
		if err := s.RunTimer(ctx, "private-one", team, at, v, func() (core.TimerResult, error) { return v, nil }); err != nil {
			t.Fatal(err)
		}
	}
	run("a", "queued", now-dayMillis-60000)
	if got := read().Items[1]; got.LastRun == nil || *got.LastRun != now-dayMillis-60000 || got.Run != nil || got.Queued != nil || got.Skipped != nil {
		t.Fatal(got)
	}
	run("b", "queued", now)
	run("a", "queued", now+60000)
	run("a", "observe", now-dayMillis)
	run("a", "script_unapproved", now-360000)
	run("a", "empty_stdout", now-300000)
	run("a", "send_failed", now-240000)
	run("a", "queued", now-180000)
	run("a", "timeout", now-120000)
	run("a", "interrupted", now-60000)
	if _, err = s.db.Exec("INSERT INTO timer_runs VALUES('private-two','a/report',?,'bad')", now); err != nil {
		t.Fatal(err)
	}
	got := read()
	wire, err := json.Marshal(got)
	if err != nil || strings.Contains(string(wire), "private") || strings.Contains(string(wire), "sent") || strings.Contains(string(wire), "reason") {
		t.Fatalf("%s %v", wire, err)
	}
	b, e := got.Items[0], got.Items[1]
	if b.Matches == nil || *b.Matches != 3 || *b.MatchingSeats != 2 || b.Run != nil || b.LastRun != nil ||
		e.Run == nil || *e.Run != 6 || *e.Queued != 1 || *e.Skipped != 3 || *e.LastRun != now-120000 || e.Matches != nil {
		t.Fatal(string(wire))
	}
	if _, err = s.db.Exec("DROP TABLE timer_runs; DROP TABLE polling_events"); err != nil {
		t.Fatal(err)
	}
	if got := read(); got.Items[0].Matches != nil || got.Items[1].Run != nil {
		t.Fatal("legacy store")
	}
	var n int
	if err := s.db.QueryRow("SELECT count(*) FROM sqlite_master WHERE name IN ('polling_events','timer_runs')").Scan(&n); err != nil || n != 0 {
		t.Fatal("read repaired history")
	}
}
