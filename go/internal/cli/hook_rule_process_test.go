package cli

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"errors"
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
				const n = 20
				for i := range n {
					add(fmt.Sprintf("view-%d", i), "gh run view 123", session)
					add(fmt.Sprintf("watch-%d", i), "gh run watch 123", session)
				}
				add("watch-0", "gh run watch 123", session)
				add("", "gh pr checks 123 --watch", session)
				add("", "gh pr checks 123 --watch", session)
				add("loop", "while true; do gh run view 42 --json status; sleep 10; done", session)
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
				// digest-v1.md, Polling observations: "A busy store, crash or failed
				// proof can lose an observation without affecting the call." The hook
				// commits Core first, then spends what is left of ruleHookBudget on the
				// private history. A callback that exited within that budget never hit
				// its deadline, and nothing else writes the history here, so each of
				// its observations must be recorded. A slower one may be lost.
				var key []byte
				if err := history.QueryRowContext(w.ctx, "SELECT secret FROM polling_key WHERE id=1").Scan(&key); err != nil {
					t.Fatal(err)
				}
				rule := w.rows("SELECT team_id FROM digest_rule_revisions WHERE rule_id='poll' LIMIT 1")[0]["team_id"].(string) + "/poll"
				seat := w.rows("SELECT id FROM identities WHERE name='Rule Reader'")[0]["id"].(string)
				keyed := func(id string) int64 {
					event := sha256.Sum256([]byte(provider + "\x00" + session + "\x00" + id))
					mac := hmac.New(sha256.New, key)
					mac.Write([]byte(rule + "\x00" + seat + "\x00" + provider + "\x00" + hex.EncodeToString(event[:])))
					return int64(binary.BigEndian.Uint64(mac.Sum(nil)))
				}
				recorded := map[int64]bool{}
				polled, err := history.QueryContext(w.ctx, "SELECT rowid,rule=? AND seat=? AND driver=? AND matcher='polling' AND decision='would_block' AND at_ms>0 FROM polling_events", rule, seat, provider)
				if err != nil {
					t.Fatal(err)
				}
				for polled.Next() {
					var id int64
					var valid bool
					if err := polled.Scan(&id, &valid); err != nil || !valid {
						t.Fatalf("wrong polling observation %d: %v", id, err)
					}
					recorded[id] = true
				}
				if err := errors.Join(polled.Err(), polled.Close()); err != nil {
					t.Fatal(err)
				}
				// Calls without a tool-use ID count independently under fresh keys.
				required := map[int64]bool{}
				var idless, idlessInBudget int
				var lost []string
				for i, r := range results[1:] {
					input, _ := steps[i+1]["input"].(map[string]any)
					if input == nil || input["session_id"] != session || input["tool_name"] != "Bash" {
						continue
					}
					id := input["tool_use_id"].(string)
					command := input["tool_input"].(map[string]any)["command"].(string)
					inBudget := *r.ElapsedMs < float64(ruleHookBudget.Milliseconds())
					switch {
					case id == "" && strings.HasPrefix(command, "gh pr checks "):
						idless++
						if inBudget {
							idlessInBudget++
						}
					case strings.HasPrefix(id, "watch-") || id == "loop" || id == "enabled":
						required[keyed(id)] = required[keyed(id)] || inBudget
					default:
						continue
					}
					if !inBudget {
						lost = append(lost, fmt.Sprintf("%s %.0fms", id, *r.ElapsedMs))
					}
				}
				if len(required) != n+2 || idless != 2 {
					t.Fatalf("expected %d keyed and 2 ID-less polling calls, got %d and %d", n+2, len(required), idless)
				}
				for id, inBudget := range required {
					if inBudget && !recorded[id] {
						t.Fatalf("polling observation %d within the %v budget was not recorded", id, ruleHookBudget)
					}
					delete(recorded, id)
				}
				if len(recorded) < idlessInBudget || len(recorded) > idless {
					t.Fatalf("got %d ID-less polling observations, want %d to %d", len(recorded), idlessInBudget, idless)
				}
				t.Logf("%s polling callbacks over budget: %v", provider, lost)
				for i, samples := range timings {
					slices.Sort(samples)
					t.Logf("%s %s/%s matched=%t n=%d p50=%.2fms p95=%.2fms", provider, runtime.GOOS, runtime.GOARCH, i == 1, n, samples[n/2-1], samples[n*95/100-1])
				}
			})
		})
	}
}
