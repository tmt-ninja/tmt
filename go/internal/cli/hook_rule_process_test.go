package cli

import (
	"crypto/sha256"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// The model-free provider supplies documented envelopes and measures each
// callback from process start through exit, including the verified pane probe.
func TestDigestRuleHookProcess(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
				p := w.providerScenario()
				caller := p.owner()
				lead := caller.jsonCommand("name", "Rule Lead", "-s")["id"].(string)
				caller.jsonCommand("identity", "create", "Rule Reader")
				caller.jsonCommand("room", "create", "rules")
				for _, name := range []string{"Rule Lead", "Rule Reader"} {
					caller.jsonCommand("room", "join", "rules", "--identity", name)
				}
				w.mutate("INSERT INTO orchestration_leads(identity_id) VALUES ('" + lead + "')")
				set := func(rev uint64, enabled bool) {
					t.Helper()
					store, err := storage.Open(w.ctx, home.Root{Dir: w.root, Database: w.database, Config: w.config})
					if err != nil {
						t.Fatal(err)
					}
					defer store.Close()
					q := core.DigestRuleInput{Team: "rules", Id: "ci", IfRevision: &rev, Reason: "measure watches", Enabled: &enabled}
					if rev == 0 {
						q.Rule = &core.DigestRule{Trigger: core.DigestRuleTrigger{Kind: "hook", Tool: "shell", Pattern: "^gh run watch "}, Output: core.DigestRuleOutput{Action: "block", Message: "Use notifications."}}
					}
					if _, err := store.DigestRules(w.ctx, "set", q, core.IdentityID(lead), uint64(time.Now().UnixMilli())); err != nil {
						t.Fatal(err)
					}
					q.Id = "poll"
					if rev == 0 {
						q.Rule = &core.DigestRule{Trigger: core.DigestRuleTrigger{Kind: "hook", Tool: "shell", Matcher: "polling"}}
					}
					if _, err := store.DigestRules(w.ctx, "set", q, core.IdentityID(lead), uint64(time.Now().UnixMilli())); err != nil {
						t.Fatal(err)
					}
				}
				set(0, true)
				const session = "11111111-1111-4111-8111-111111111111"
				start := claudeHookStep("SessionStart", "startup", session, "")
				if provider == "codex" {
					start = codexStart("startup", session, "gpt-5")
				}
				steps := []map[string]any{start}
				add := func(id, command, sid string) map[string]any {
					step := map[string]any{"args": []string{"__rule-hook", provider}, "measure": true, "input": map[string]any{
						"hook_event_name": "PreToolUse", "session_id": sid, "turn_id": "turn", "tool_name": "Bash", "tool_use_id": id, "tool_input": map[string]any{"command": command}}}
					steps = append(steps, step)
					return step
				}
				var pollingSteps []int
				const n = 20
				for i := range n {
					add(fmt.Sprintf("view-%d", i), "gh run view 123", session)
					add(fmt.Sprintf("watch-%d", i), "gh run watch 123", session)
					pollingSteps = append(pollingSteps, len(steps)-1)
				}
				add("watch-0", "gh run watch 123", session)
				add("", "gh pr checks 123 --watch", session)
				pollingSteps = append(pollingSteps, len(steps)-1)
				add("", "gh pr checks 123 --watch", session)
				pollingSteps = append(pollingSteps, len(steps)-1)
				add("loop", "while true; do gh run view 42 --json status; sleep 10; done", session)
				pollingSteps = append(pollingSteps, len(steps)-1)
				add("wrong", "gh run watch 123", "another-session")
				if provider == "codex" {
					add("shared", "gh run watch 123", session)["sharedCodex"] = true
				} else {
					add("background", "gh run watch 123", session)["input"].(map[string]any)["tool_input"] = map[string]any{"command": "gh run watch 123", "run_in_background": true}
					add("monitor", "gh run watch 123", session)["input"].(map[string]any)["tool_name"] = "Monitor"
				}
				add("bad", "gh run watch 123", session)["input"] = "invalid"
				add("oversize", "gh run watch "+strings.Repeat("x", 65536), session)
				reject := filepath.Join(w.sandbox, "reject")
				add("rejected", "gh run watch 123", session)["checkpoint"] = reject
				busy := filepath.Join(w.sandbox, "busy")
				add("busy", "gh run watch 123", session)["checkpoint"] = busy
				off := filepath.Join(w.sandbox, "disable")
				on := filepath.Join(w.sandbox, "enable")
				add("disabled", "gh run watch 123", session)["checkpoint"] = off
				add("enabled", "gh run watch 123", session)["checkpoint"] = on
				pollingSteps = append(pollingSteps, len(steps)-1)
				writer, err := sql.Open("sqlite", w.database)
				if err != nil {
					t.Fatal(err)
				}
				defer writer.Close()
				var lock *sql.Tx
				defer func() {
					if lock != nil {
						_ = lock.Rollback()
					}
				}()
				const launchRows = "SELECT * FROM launch_observations ORDER BY binding_id, owner_pid, owner_start"
				var before []map[string]any
				unchanged := func(reason string) {
					t.Helper()
					if got := w.rows(launchRows); !reflect.DeepEqual(got, before) {
						t.Errorf("%s changed launch_observations", reason)
					}
				}
				checkpoints := map[string]func(){
					reject: func() {
						before = w.rows(launchRows)
						if len(before) != 1 || before[0]["status"] != "admitted" || before[0]["reason"] != nil {
							t.Fatalf("expected a healthy launch: %v", before)
						}
						// Reject the event while allowing a separate diagnostic transaction.
						// A locked store alone would hide a spurious session-learning write.
						w.mutate(fmt.Sprintf(`CREATE TRIGGER reject_rule_event BEFORE UPDATE ON change_cursor
 WHEN (SELECT COUNT(*) FROM digest_rule_events)>%d BEGIN SELECT RAISE(ABORT,'reject event'); END`, n))
					},
					busy: func() {
						w.mutate("DROP TRIGGER reject_rule_event")
						unchanged("failed rule write")
						before = w.rows(launchRows)
						lock, err = writer.BeginTx(w.ctx, nil)
						if err != nil {
							t.Fatal(err)
						}

						if _, err := lock.ExecContext(w.ctx, "UPDATE change_cursor SET value=value WHERE id=1"); err != nil {
							t.Fatal(err)
						}
					},
					off: func() {
						if err := lock.Rollback(); err != nil {
							t.Fatal(err)
						}
						unchanged("busy store")
						set(1, false)
					},
					on: func() { set(2, true) },
				}
				scenario, report := p.writeScenario("rules", steps)
				results := p.launch(filepath.Join(w.sandbox, "home"), report, checkpoints, w.executable, "run", "--no-channel", "--save", "Rule Reader", p.runtime[provider], w.executable, scenario, report)
				requireCleanResults(t, results, len(steps))
				if status := p.exitStatus(strings.TrimSuffix(report, ".json") + ".log"); status != "0" {
					t.Fatalf("launcher exit %s", status)
				}
				p.waitRuntimeExit(provider)
				for _, file := range []string{".claude/settings.json", ".codex/config.toml"} {
					if _, err := os.Lstat(filepath.Join(w.sandbox, "home", file)); !os.IsNotExist(err) {
						t.Fatalf("unexpected provider config %s: %v", file, err)
					}
				}
				var timings [2][]float64
				for i, r := range results[1:] {
					if r.Stdout != "" || r.ElapsedMs == nil {
						t.Fatalf("callback %d: %+v", i, r)
					}
					if i < 2*n {
						timings[i%2] = append(timings[i%2], *r.ElapsedMs)
					}
				}
				rows := w.rows("SELECT revision,outcome,evidence,event_id FROM digest_rule_events ORDER BY revision")
				if len(rows) != n+1 {
					t.Fatalf("got %d events, expected %d", len(rows), n+1)
				}
				want := map[string]bool{}
				for i := range n {
					want[fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00watch-%d", provider, session, i))))] = true
				}
				want[fmt.Sprintf("%x", sha256.Sum256([]byte(provider+"\x00"+session+"\x00enabled")))] = true
				for i, row := range rows {
					if !want[row["event_id"].(string)] {
						t.Fatalf("unexpected event key %v", row["event_id"])
					}
					delete(want, row["event_id"].(string))
					rev := int64(1)
					if i == n {
						rev = 3
					}
					evidence := row["evidence"].(string)
					if row["revision"] != rev || row["outcome"] != "block" || !strings.Contains(evidence, `"mode":"observe"`) || strings.Contains(encode(row), "gh run") {
						t.Fatalf("wrong observation %d: %v", i, row)
					}
				}
				history, err := sql.Open("sqlite", "file:"+filepath.Join(w.root, "digest", "history", "history.sqlite")+"?mode=ro")
				if err != nil {
					t.Fatal(err)
				}
				defer history.Close()
				// Contract (extensions/tmt-digest/contracts/digest-v1.md, "Polling observations"):
				// "A busy store, crash or failed proof can lose an observation without affecting the call."
				// Every polling callback that completed inside observeRuleHook's 500 ms budget must be recorded;
				// only callbacks that hit the 500 ms budget may drop an observation.
				budgeted := 0
				for _, idx := range pollingSteps {
					if *results[idx].ElapsedMs >= 500 {
						budgeted++
					}
				}
				minExpected := len(pollingSteps) - budgeted
				var total, verified int
				if err := history.QueryRowContext(w.ctx, `SELECT count(*),sum(driver=? AND matcher='polling' AND decision='would_block' AND rule LIKE '%/poll' AND at_ms>0) FROM polling_events`, provider).Scan(&total, &verified); err != nil || total < minExpected || total > len(pollingSteps) || verified != total {
					t.Fatalf("polling observations %d verified %d (want %d..%d, budgeted=%d): %v", total, verified, minExpected, len(pollingSteps), budgeted, err)
				}
				for i, samples := range timings {
					slices.Sort(samples)
					t.Logf("%s %s/%s matched=%t n=%d p50=%.2fms p95=%.2fms", provider, runtime.GOOS, runtime.GOARCH, i == 1, n, samples[n/2-1], samples[n*95/100-1])
				}
			})
		})
	}
}
