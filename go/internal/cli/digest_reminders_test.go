package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

func TestReminderLocalAuthority(t *testing.T) {
	for _, tc := range []struct {
		name, chain string
		want        bool
	}{
		{"local", callerShellChain, true}, {"ambiguous", "", false}, {"remote device", "71 1 /bin/tmt-remote\n", false}, {"agent", callerProviderChain, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := callerSelector{lookup: callerKindLookup(nil), ancestry: callerKindPS(tc.chain, nil, nil)}
			kind, chain := c.callerEvidence(t.Context(), os.Getpid(), time.Second)
			if got := kind == callerHuman && localRuleCaller(chain, &output.Failure{Code: "IDENTITY_REQUIRED"}, callerClaim{}, core.EndpointProbe{}); got != tc.want {
				t.Fatal(kind, chain)
			}
		})
	}
	t.Run("agent pane", func(t *testing.T) {
		claim := callerClaim{serverPID: 3}
		claim.pane.Server = "/tmp/private"
		claim.pane.PaneID = "%1"
		probe := core.EndpointProbe{Server: core.ServerEvidence{Host: "tmux", Socket: claim.pane.Server, PID: 3, ID: "server"}, State: core.EndpointProbeLive, Panes: []core.PaneObservation{{ID: "%1", PID: 4, MarkerEmpty: true}}}
		if !localRuleCaller([]string{"tmux"}, nil, claim, probe) {
			t.Fatal("empty pane denied")
		}
		probe.Panes[0].MarkerEmpty = false
		probe.Panes[0].Marker = &core.BindingMarker{}
		if localRuleCaller([]string{"tmux"}, nil, claim, probe) {
			t.Fatal("agent pane admitted")
		}
	})
	t.Run("explicit identity", func(t *testing.T) {
		var out, stderr bytes.Buffer
		if (application{}).runAPI([]string{"--identity", "owner"}, &out, &stderr) == 0 || !strings.Contains(stderr.String(), "--identity") {
			t.Fatal(stderr.String())
		}
	})
}

// Every boundary is started twice. A start that runs out of time gives no
// reminder and logs why; the next start of that boundary then owes it. One start
// is forced out of time, and any other may be late on a slow machine.
func TestReminderCompactProcess(t *testing.T) {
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
				store, err := storage.Open(w.ctx, home.Root{Dir: w.root, Database: w.database, Config: w.config})
				if err != nil {
					t.Fatal(err)
				}
				defer store.Close()
				for id, prompt := range map[string]string{"a": "Check the inbox.", "b": strings.Repeat("X", 4096)} {
					q := core.DigestRuleInput{Team: "rules", Id: id, IfRevision: new(uint64), Reason: "review", Rule: &core.DigestRule{Mode: "enforce", Trigger: core.DigestRuleTrigger{Kind: "discipline", Mode: "compact"}, Output: core.DigestRuleOutput{Prompt: prompt}}}
					if _, err := store.DigestRules(w.ctx, "set", q, core.IdentityID(lead), hookNowMs()); err != nil {
						t.Fatal(err)
					}
				}
				const session = "11111111-1111-4111-8111-111111111111"
				step := func(source string) map[string]any {
					m := claudeHookStep("SessionStart", source, session, "")
					if provider == "codex" {
						m = codexStart(source, session, "gpt-5")
					}
					m["measure"] = true
					return m
				}
				sandbox, err := filepath.EvalSymlinks(w.sandbox)
				if err != nil {
					t.Fatal(err)
				}
				dir := filepath.Join(sandbox, "home")
				installTurnEndHook(t, w, provider, dir)
				path := filepath.Join(dir, ".claude", "projects", "-workspace", session+".jsonl")
				marker := `{"type":"system","subtype":"compact_boundary"}`
				if provider == "codex" {
					path = filepath.Join(dir, ".codex", "sessions", "rollout-test-"+session+".jsonl")
					marker = `{"type":"compacted","payload":{}}`
				}
				const n = 20
				// The first start of a boundary: its write outlasts any limit.
				const forced = 5
				root := home.Root{Dir: w.root}
				checkpoints, logged := map[string]func(){}, make([]int, 2*n+4)
				at := func(i int, m map[string]any, before func()) map[string]any {
					checkpoint := filepath.Join(sandbox, fmt.Sprintf("step-%d", i))
					m["checkpoint"] = checkpoint
					checkpoints[checkpoint] = func() {
						logged[i] = len(compactOmissions(t, root))
						before()
					}
					return m
				}
				// No path is a valid hook too. It must survive a process retry.
				steps := []map[string]any{step("startup"), at(1, step("compact"), func() {}), at(2, step("compact"), func() {})}
				var transcript string
				// Replay identical stdin in a fresh hook process after unrelated
				// transcript growth, then compact again in the same session.
				for i := range 2 * n {
					m := step("compact")
					m["input"].(map[string]any)["transcript_path"] = path
					steps = append(steps, at(len(steps), m, func() {
						if i%2 == 0 {
							transcript += marker + "\n"
						} else {
							transcript += `{"type":"progress","payload":{"type":"compacted","subtype":"compact_boundary"}}` + "\n"
						}
						writeFixture(t, path, transcript)
						switch i + 3 {
						case forced:
							// Each new record advances the change cursor. Other writes of
							// the hook do too, but add no record.
							records := len(w.rows("SELECT event_id FROM digest_rule_events"))
							w.mutate("CREATE VIEW endless AS WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n) SELECT i FROM n",
								fmt.Sprintf(`CREATE TRIGGER late_reminder AFTER UPDATE ON change_cursor
									WHEN (SELECT count(*) FROM digest_rule_events) > %d BEGIN SELECT count(*) FROM endless; END`, records))
						case forced + 1:
							w.mutate("DROP TRIGGER late_reminder", "DROP VIEW endless")
						}
					}))
				}
				steps = append(steps, at(len(steps), step("startup"), func() {}))
				scenario, report := p.writeScenario("compact", steps)
				results := p.launch(dir, report, checkpoints, w.executable, "run", "--no-channel", "--save", "Rule Reader", p.runtime[provider], w.executable, scenario, report)
				requireCleanResults(t, results, len(steps))
				if status := p.exitStatus(strings.TrimSuffix(report, ".json") + ".log"); status != "0" {
					t.Fatal(status)
				}
				var samples []float64
				omissions := compactOmissions(t, root)
				owed, given := false, 0
				for i, r := range results {
					text := hookContext(t, r.Stdout)
					const line = "Reminder: Check the inbox."
					if i == 0 || i == len(steps)-1 {
						if strings.Contains(text, line) {
							t.Fatal("startup injected")
						}
						continue
					}
					if i%2 == 1 {
						owed = true
					}
					why := omissions[logged[i]:logged[i+1]]
					count, notes := strings.Count(text, line), strings.Index(text, "Context was compacted.")
					if len(text) > hookContextLimit || strings.Contains(text, "XXXX") || notes < 0 || r.ElapsedMs == nil ||
						count > 1 || count == 1 && (!owed || strings.Index(text, line) < notes) {
						t.Fatalf("step %d, owed %t: context %q, omissions %+v", i, owed, text, why)
					}
					if count == 0 && owed && (len(why) != 1 || why[0].Reason != "deadline") {
						t.Fatalf("step %d lost its reminder without running out of time: %q, omissions %+v", i, text, why)
					}
					if i == forced && count != 0 {
						t.Fatalf("the forced time-out gave %q", text)
					}
					if count == 1 {
						owed = false
						given++
					}
					if i%2 == 1 && i > 2 {
						samples = append(samples, *r.ElapsedMs)
					}
				}
				if given == 0 {
					t.Fatalf("no start gave its reminder in time: %+v", omissions)
				}
				slices.Sort(samples)
				p95 := samples[n*95/100-1]
				t.Logf("%s n=%d given=%d p95=%.2fms", provider, n, given, p95)
				if p95 >= float64((hookBudget - hookParentReserve).Milliseconds()) {
					t.Fatal("hook budget exceeded")
				}
				// Each given reminder has its own boundary; the one without a path has none.
				if got := len(w.rows("SELECT DISTINCT json_extract(evidence,'$.hookEvent') FROM digest_rule_events")); got != given {
					t.Fatalf("got %d distinct compactions, want %d", got, given)
				}
				for _, outcome := range []string{"injected", "no_space"} {
					if got := len(w.rows("SELECT event_id FROM digest_rule_events WHERE outcome='" + outcome + "'")); got != given {
						t.Fatalf("%s count %d", outcome, got)
					}
				}
			})
		})
	}
}

// Exercise the real recorded-person lookup, binding fence and rule transaction
// with controlled ancestry, independent of the test runner's own provider.
func TestReminderRecordedPerson(t *testing.T) {
	runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
		storagetest.ConfigureUserName(t, w.root, "Board Ada")
		person := w.api("user.identity", map[string]any{}, "")
		id, ok := person.body["identityId"].(string)
		if person.status != 0 || !ok {
			t.Fatalf("recorded person %+v", person)
		}
		w.jsonCommand("room", "create", "review")
		root := home.Root{Dir: w.root, Database: w.database, Config: w.config}
		store, err := storage.Open(w.ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		q := core.DigestRuleInput{Team: "review"}
		for _, tc := range []struct {
			name, chain string
			allow       bool
		}{
			{"local", callerShellChain, true},
			{"ambiguous", "", false},
			{"device", "71 1 /bin/tmt-remote\n", false},
			{"provider", callerProviderChain, false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				app := application{caller: callerSelector{lookup: callerKindLookup(nil), ancestry: callerKindPS(tc.chain, nil, nil)}}
				actor := app.ruleActor(t.Context(), root, store, false)
				if actor.LocalHuman != tc.allow || tc.allow && string(actor.ID) != id {
					t.Fatalf("actor %+v", actor)
				}
				if _, err := store.DigestRulesAs(t.Context(), "list", q, actor, hookNowMs()); (err == nil) != tc.allow {
					t.Fatalf("list %v", err)
				}
			})
		}
		if result := w.api("digest.rules.list", q, id); result.status == 0 {
			t.Fatal("explicit API actor admitted")
		}
	})
}
