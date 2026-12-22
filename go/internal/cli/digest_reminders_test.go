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

func TestReminderCompactProcess(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
				p := w.providerScenario()
				caller := p.owner()
				lead := caller.jsonCommand("name", "Rule Lead", "-s")["id"].(string)
				reader := core.IdentityID(field(caller.jsonCommand("identity", "create", "Rule Reader"), "identity.id").(string))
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
				// No path is a valid hook too. It must survive a process retry.
				steps := []map[string]any{step("startup"), step("compact"), step("compact")}
				checkpoints := map[string]func(){}
				var transcript string
				// Replay identical stdin in a fresh hook process after unrelated
				// transcript growth, then compact again in the same session.
				for i := range 2 * n {
					m := step("compact")
					m["input"].(map[string]any)["transcript_path"] = path
					checkpoint := filepath.Join(sandbox, fmt.Sprintf("boundary-%d", i))
					m["checkpoint"] = checkpoint
					checkpoints[checkpoint] = func() {
						if i%2 == 0 {
							transcript += marker + "\n"
						} else {
							transcript += `{"type":"progress","payload":{"type":"compacted","subtype":"compact_boundary"}}` + "\n"
						}
						writeFixture(t, path, transcript)
					}
					steps = append(steps, m)
				}
				steps = append(steps, step("startup"))
				scenario, report := p.writeScenario("compact", steps)
				results := p.launch(dir, report, checkpoints, w.executable, "run", "--no-channel", "--save", "Rule Reader", p.runtime[provider], w.executable, scenario, report)
				requireCleanResults(t, results, len(steps))
				if status := p.exitStatus(strings.TrimSuffix(report, ".json") + ".log"); status != "0" {
					t.Fatal(status)
				}
				var samples []float64
				for i, r := range results {
					text := hookContext(t, r.Stdout)
					const line = "Reminder: Check the inbox."
					if i == 0 || i == len(steps)-1 {
						if strings.Contains(text, line) {
							t.Fatal("startup injected")
						}
						continue
					}
					if i%2 == 0 {
						if strings.Contains(text, line) || !strings.Contains(text, "Context was compacted.") {
							t.Fatalf("retry %d duplicated reminder or lost notes", i)
						}
						continue
					}
					if len(text) > hookContextLimit || strings.Contains(text, "XXXX") || strings.Count(text, line) != 1 || strings.Index(text, "Context was compacted.") < 0 || strings.Index(text, line) < strings.Index(text, "Context was compacted.") || r.ElapsedMs == nil {
						t.Fatalf("step %d context %q, last omission %+v", i, text, readCompactReminderNote(t, home.Root{Dir: w.root}, reader))
					}
					if i > 2 {
						samples = append(samples, *r.ElapsedMs)
					}
				}
				if note := readCompactReminderNote(t, home.Root{Dir: w.root}, reader); note.Owed || note.Failure != "" {
					t.Fatalf("delivered reminders left %+v", note)
				}
				slices.Sort(samples)
				p95 := samples[n*95/100-1]
				t.Logf("%s n=%d p95=%.2fms", provider, n, p95)
				if p95 >= float64((hookBudget - hookParentReserve).Milliseconds()) {
					t.Fatal("hook budget exceeded")
				}
				if got := len(w.rows("SELECT DISTINCT json_extract(evidence,'$.hookEvent') FROM digest_rule_events WHERE json_extract(evidence,'$.hookEvent') LIKE 'boundary:%'")); got != n {
					t.Fatalf("got %d distinct transcript boundaries, want %d", got, n)
				}
				for _, outcome := range []string{"injected", "no_space"} {
					if got := len(w.rows("SELECT event_id FROM digest_rule_events WHERE outcome='" + outcome + "'")); got != n+1 {
						t.Fatalf("%s count %d", outcome, got)
					}
				}
			})
		})
	}
}

// The write is refused for one compaction only, so the omission does not
// depend on load. Without a boundary the next start's key is already used, so
// only the owed note can give the reminder back.
func TestReminderOwedProcess(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
				p := w.providerScenario()
				caller := p.owner()
				lead := caller.jsonCommand("name", "Rule Lead", "-s")["id"].(string)
				reader := core.IdentityID(field(caller.jsonCommand("identity", "create", "Rule Reader"), "identity.id").(string))
				caller.jsonCommand("room", "create", "rules")
				for _, name := range []string{"Rule Lead", "Rule Reader"} {
					caller.jsonCommand("room", "join", "rules", "--identity", name)
				}
				w.mutate("INSERT INTO orchestration_leads(identity_id) VALUES ('" + lead + "')")
				root := home.Root{Dir: w.root, Database: w.database, Config: w.config}
				store, err := storage.Open(w.ctx, root)
				if err != nil {
					t.Fatal(err)
				}
				defer store.Close()
				q := core.DigestRuleInput{Team: "rules", Id: "a", IfRevision: new(uint64), Reason: "review", Rule: &core.DigestRule{Mode: "enforce", Trigger: core.DigestRuleTrigger{Kind: "discipline", Mode: "compact"}, Output: core.DigestRuleOutput{Prompt: "Check the inbox."}}}
				if _, err := store.DigestRules(w.ctx, "set", q, core.IdentityID(lead), hookNowMs()); err != nil {
					t.Fatal(err)
				}
				const session = "11111111-1111-4111-8111-111111111111"
				sandbox, err := filepath.EvalSymlinks(w.sandbox)
				if err != nil {
					t.Fatal(err)
				}
				step := func(source, checkpoint string) map[string]any {
					m := claudeHookStep("SessionStart", source, session, "")
					if provider == "codex" {
						m = codexStart(source, session, "gpt-5")
					}
					if checkpoint != "" {
						m["checkpoint"] = filepath.Join(sandbox, checkpoint)
					}
					return m
				}
				refused := false
				checkpoints := map[string]func(){
					filepath.Join(sandbox, "refuse"): func() {
						w.mutate("CREATE TRIGGER refuse_reminder BEFORE INSERT ON digest_rule_events BEGIN SELECT RAISE(ABORT,'refused'); END")
					},
					filepath.Join(sandbox, "allow"): func() {
						note := readCompactReminderNote(t, root, reader)
						refused = note.Owed && strings.HasPrefix(note.Failure, "store-")
						w.mutate("DROP TRIGGER refuse_reminder")
					},
				}
				steps := []map[string]any{step("startup", ""), step("compact", "refuse"), step("compact", "allow"), step("compact", "")}
				dir := filepath.Join(sandbox, "home")
				scenario, report := p.writeScenario("owed", steps)
				results := p.launch(dir, report, checkpoints, w.executable, "run", "--no-channel", "--save", "Rule Reader", p.runtime[provider], w.executable, scenario, report)
				requireCleanResults(t, results, len(steps))
				if status := p.exitStatus(strings.TrimSuffix(report, ".json") + ".log"); status != "0" {
					t.Fatal(status)
				}
				const line = "Reminder: Check the inbox."
				if text := hookContext(t, results[1].Stdout); !strings.Contains(text, "Context was compacted.") || strings.Contains(text, line) || !refused {
					t.Fatalf("refused start: owed note %v, context %q", refused, text)
				}
				// The reminder is given by one of the later starts, once; on a
				// loaded runner it may instead stay owed.
				given := 0
				for _, r := range results[2:] {
					given += strings.Count(hookContext(t, r.Stdout), line)
				}
				if note := readCompactReminderNote(t, root, reader); given > 1 || (given == 0) != note.Owed {
					t.Fatalf("given %d, note %+v", given, note)
				}
			})
		})
	}
}

// Exercise the real recorded-person lookup, binding fence and rule transaction
// with controlled ancestry, independent of the test runner's own provider.
func TestReminderRecordedPerson(t *testing.T) {
	runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
		w.jsonCommand("config", "set", "user.name", "Board Ada", "--global")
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
