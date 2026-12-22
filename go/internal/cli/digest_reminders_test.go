package cli

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	_ "modernc.org/sqlite"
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
				// Surface any omitted reminder step/reason on stderr without affecting stdout.
				w.env["TMT_HOOK_DEBUG"] = "1"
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
						t.Fatalf("step %d context %q stderr %q", i, text, r.Stderr)
					}
					if i > 2 {
						samples = append(samples, *r.ElapsedMs)
					}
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

type expiredWriteStore struct {
	*storage.Storage
}

func (s expiredWriteStore) DigestCompaction(ctx context.Context, b core.Binding, driver core.DriverName, event string, remaining int, now uint64) (string, bool, error) {
	expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Millisecond))
	defer cancel()
	return s.Storage.DigestCompaction(expired, b, driver, event, remaining, now)
}

func TestCompactRemindersOmittedAndDeliveredOnce(t *testing.T) {
	const (
		session = "11111111-1111-4111-8111-111111111111"
		want    = "Reminder: Check the inbox.\n"
	)
	for _, provider := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		t.Run(string(provider), func(t *testing.T) {
			runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
				lead := w.jsonCommand("identity", "create", "Rule Lead")["identity"].(map[string]any)["id"].(string)
				reader := w.jsonCommand("identity", "create", "Rule Reader")["identity"].(map[string]any)["id"].(string)
				w.jsonCommand("room", "create", "rules")
				for _, name := range []string{"Rule Lead", "Rule Reader"} {
					w.jsonCommand("room", "join", "rules", "--identity", name)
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
				bindingID := "22222222-2222-4222-8222-222222222222"
				w.mutate(fmt.Sprintf(`INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,pane_pid,bound_at,last_verified_at,runtime_state,runtime_pid,runtime_start_identity,observed_provider_session_id)
VALUES('%s','%s','tmux','%%1','srv','/tmp/sock',1,'start',2,'2026-12-22T12:00:00Z','2026-12-22T12:00:00Z','running',3,'start','%s')`, bindingID, reader, session))
				b := core.Binding{
					ID:         core.BindingID(bindingID),
					IdentityID: core.IdentityID(reader),
					Server:     core.ServerEvidence{Host: "tmux", ID: "srv", Socket: "/tmp/sock", PID: 1, StartTime: "start"},
					PaneID:     "%1",
					PanePID:    2,
					Session: core.BindingSessionState{
						RuntimeState:      "running",
						Runtime:           &core.ProcessIncarnation{PID: 3, StartIdentity: "start"},
						ProviderSessionID: new(session),
					},
				}

				base := time.Now()
				call := func(payload string, deadline time.Time, deps compactReminderDeps) (string, string) {
					t.Helper()
					ctx, cancel := context.WithDeadline(w.ctx, deadline)
					defer cancel()
					ctx, state := withHookBudget(ctx)
					state.provider = provider
					state.payload = []byte(payload)
					got := compactRemindersWithDeps(ctx, root, b, true, hookContextLimit, deps)
					return got, state.reminderOmitted
				}
				defaultDeps := func(now time.Time, boundary func(context.Context, home.Root, string, string) uint64) compactReminderDeps {
					d := defaultCompactReminderDeps()
					d.now = func() time.Time { return now }
					if boundary != nil {
						d.boundary = func(core.DriverName) func(context.Context, home.Root, string, string) uint64 { return boundary }
					}
					return d
				}
				wantDiag := func(step, reason string) string {
					return fmt.Sprintf("%s: compact reminder omitted: %s %s\n", flavor.Binary, step, reason)
				}
				eventCount := func() int {
					return len(w.rows("SELECT event_id FROM digest_rule_events"))
				}
				withPath := `{"transcript_path":"/tmp/session.jsonl"}`
				fixedBoundary := func(end uint64) func(context.Context, home.Root, string, string) uint64 {
					return func(context.Context, home.Root, string, string) uint64 { return end }
				}

				// 1. Budget closed before work starts.
				t.Run("budget", func(t *testing.T) {
					called := false
					d := defaultDeps(base.Add(time.Second-hookCommitReserve), func(context.Context, home.Root, string, string) uint64 {
						called = true
						return 10
					})
					d.open = func(context.Context, home.Root) (compactReminderStore, error) {
						called = true
						return nil, nil
					}
					got, diag := call(withPath, base.Add(time.Second), d)
					if got != "" || diag != wantDiag("budget", "closed") || called || eventCount() != 0 {
						t.Fatalf("got=%q diag=%q called=%v events=%d", got, diag, called, eventCount())
					}
					// Next compact start of the same boundary delivers once, then never repeats.
					okDeps := defaultDeps(base, fixedBoundary(10))
					if got, diag := call(withPath, base.Add(time.Second), okDeps); got != want || diag != "" {
						t.Fatalf("recovery got=%q diag=%q", got, diag)
					}
					if got, diag := call(withPath, base.Add(time.Second), okDeps); got != "" || diag != "" {
						t.Fatalf("repeat got=%q diag=%q", got, diag)
					}
				})

				// 2. Boundary lookup times out; store must not be opened.
				t.Run("boundary timeout", func(t *testing.T) {
					openCalled := false
					d := defaultDeps(base, fixedBoundary(20))
					d.timeout = func(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
						return context.WithDeadline(ctx, time.Now().Add(-time.Millisecond))
					}
					d.open = func(context.Context, home.Root) (compactReminderStore, error) {
						openCalled = true
						return nil, nil
					}
					got, diag := call(withPath, time.Now().Add(time.Second), d)
					if got != "" || diag != wantDiag("boundary", "timeout") || openCalled {
						t.Fatalf("got=%q diag=%q openCalled=%v", got, diag, openCalled)
					}
					okDeps := defaultDeps(base, fixedBoundary(20))
					if got, diag := call(withPath, base.Add(time.Second), okDeps); got != want || diag != "" {
						t.Fatalf("recovery got=%q diag=%q", got, diag)
					}
					if got, diag := call(withPath, base.Add(time.Second), okDeps); got != "" || diag != "" {
						t.Fatalf("repeat got=%q diag=%q", got, diag)
					}
				})

				// 3. Store cannot be opened: timeout, missing, error.
				for _, tc := range []struct {
					name   string
					open   func(context.Context, home.Root) (compactReminderStore, error)
					reason string
					end    uint64
				}{
					{"open timeout", func(context.Context, home.Root) (compactReminderStore, error) {
						return nil, context.DeadlineExceeded
					}, "timeout", 30},
					{"open missing", func(context.Context, home.Root) (compactReminderStore, error) { return nil, nil }, "missing", 40},
					{"open error", func(context.Context, home.Root) (compactReminderStore, error) {
						return nil, errors.New("boom")
					}, "unknown", 50},
				} {
					t.Run(tc.name, func(t *testing.T) {
						d := defaultDeps(base, fixedBoundary(tc.end))
						d.open = tc.open
						got, diag := call(withPath, base.Add(time.Second), d)
						if got != "" || diag != wantDiag("open", tc.reason) {
							t.Fatalf("got=%q diag=%q", got, diag)
						}
						okDeps := defaultDeps(base, fixedBoundary(tc.end))
						if got, diag := call(withPath, base.Add(time.Second), okDeps); got != want || diag != "" {
							t.Fatalf("recovery got=%q diag=%q", got, diag)
						}
						if got, diag := call(withPath, base.Add(time.Second), okDeps); got != "" || diag != "" {
							t.Fatalf("repeat got=%q diag=%q", got, diag)
						}
					})
				}

				// 4. Write times out (real SQLite transaction rolled back).
				t.Run("write timeout", func(t *testing.T) {
					d := defaultDeps(base, fixedBoundary(60))
					d.open = func(ctx context.Context, r home.Root) (compactReminderStore, error) {
						s, err := storage.OpenExistingCapture(ctx, r, 0)
						if err != nil || s == nil {
							return nil, err
						}
						return expiredWriteStore{s}, nil
					}
					got, diag := call(withPath, time.Now().Add(time.Second), d)
					if got != "" || diag != wantDiag("write", "timeout") {
						t.Fatalf("got=%q diag=%q", got, diag)
					}
					okDeps := defaultDeps(base, fixedBoundary(60))
					if got, diag := call(withPath, base.Add(time.Second), okDeps); got != want || diag != "" {
						t.Fatalf("recovery got=%q diag=%q", got, diag)
					}
					if got, diag := call(withPath, base.Add(time.Second), okDeps); got != "" || diag != "" {
						t.Fatalf("repeat got=%q diag=%q", got, diag)
					}
				})

				// 5. Write hits real SQLITE_BUSY under zero wait.
				t.Run("write busy", func(t *testing.T) {
					db, err := sql.Open("sqlite", "file:"+w.database+"?_txlock=immediate&_pragma=busy_timeout(0)")
					if err != nil {
						t.Fatal(err)
					}
					defer db.Close()
					tx, err := db.BeginTx(w.ctx, nil)
					if err != nil {
						t.Fatal(err)
					}
					d := defaultDeps(base, fixedBoundary(70))
					got, diag := call(withPath, time.Now().Add(time.Second), d)
					_ = tx.Rollback()
					if got != "" || diag != wantDiag("write", "busy") {
						t.Fatalf("got=%q diag=%q", got, diag)
					}
					okDeps := defaultDeps(base, fixedBoundary(70))
					if got, diag := call(withPath, base.Add(time.Second), okDeps); got != want || diag != "" {
						t.Fatalf("recovery got=%q diag=%q", got, diag)
					}
					if got, diag := call(withPath, base.Add(time.Second), okDeps); got != "" || diag != "" {
						t.Fatalf("repeat got=%q diag=%q", got, diag)
					}
				})

				// 6. Pathless compact consumes fallback; unreadable boundary reports no_boundary without losing next visible boundary.
				t.Run("no_boundary", func(t *testing.T) {
					okDeps := defaultDeps(base, fixedBoundary(0))
					if got, diag := call(`{}`, time.Now().Add(time.Second), okDeps); got != want || diag != "" {
						t.Fatalf("pathless got=%q diag=%q", got, diag)
					}
					// Valid pathless retry is not reported as omitted.
					if got, diag := call(`{}`, time.Now().Add(time.Second), okDeps); got != "" || diag != "" {
						t.Fatalf("pathless retry got=%q diag=%q", got, diag)
					}
					// With transcript_path set, boundary=0 hitting already-consumed fallback reports no_boundary.
					got, diag := call(withPath, time.Now().Add(time.Second), okDeps)
					if got != "" || diag != wantDiag("boundary", "no_boundary") {
						t.Fatalf("no_boundary got=%q diag=%q", got, diag)
					}
					visibleDeps := defaultDeps(base, fixedBoundary(80))
					if got, diag := call(withPath, time.Now().Add(time.Second), visibleDeps); got != want || diag != "" {
						t.Fatalf("recovery got=%q diag=%q", got, diag)
					}
					if got, diag := call(withPath, time.Now().Add(time.Second), visibleDeps); got != "" || diag != "" {
						t.Fatalf("repeat got=%q diag=%q", got, diag)
					}
				})

				// 7. No qualifying compact rules never reports no_boundary.
				t.Run("no rules", func(t *testing.T) {
					w.mutate("UPDATE digest_rule_revisions SET document=json_set(document,'$.rule.enabled',json('false'))")
					d := defaultDeps(base, fixedBoundary(0))
					got, diag := call(withPath, time.Now().Add(time.Second), d)
					if got != "" || diag != "" {
						t.Fatalf("no rules got=%q diag=%q", got, diag)
					}
				})
			})
		})
	}

	// Other providers are unchanged and never consult boundary or store.
	for _, provider := range []core.DriverName{"pi", core.DriverGemini, core.DriverAgy} {
		t.Run(string(provider), func(t *testing.T) {
			called := false
			d := defaultCompactReminderDeps()
			d.open = func(context.Context, home.Root) (compactReminderStore, error) {
				called = true
				return nil, nil
			}
			ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
			defer cancel()
			ctx, state := withHookBudget(ctx)
			state.provider = provider
			state.payload = []byte(`{"transcript_path":"/tmp/session.jsonl"}`)
			got := compactRemindersWithDeps(ctx, home.Root{Dir: t.TempDir()}, core.Binding{Session: core.BindingSessionState{ProviderSessionID: new(session)}}, true, hookContextLimit, d)
			if got != "" || state.reminderOmitted != "" || called {
				t.Fatalf("%s got=%q diag=%q called=%v", provider, got, state.reminderOmitted, called)
			}
		})
	}
}

func TestCompactReminderDebugStderrOnly(t *testing.T) {
	run := hookRun{
		report:          hookReport{context: encodeHookContext("Context was compacted.\n")},
		reminderOmitted: flavor.Binary + ": compact reminder omitted: open timeout\n",
	}
	for _, tc := range []struct {
		name, debug string
		wantErr     string
	}{
		{"debug on", "1", run.reminderOmitted},
		{"debug off", "0", ""},
		{"debug unset", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := application{caller: callerSelector{lookup: func(k string) (string, bool) {
				if k == "TMT_HOOK_DEBUG" && tc.debug != "" {
					return tc.debug, true
				}
				return "", false
			}}}
			var stdout, stderr bytes.Buffer
			if status := app.publishHookParent(run, false, &stdout, &stderr); status != 0 {
				t.Fatalf("status=%d", status)
			}
			if stderr.String() != tc.wantErr {
				t.Fatalf("stderr=%q want=%q", stderr.String(), tc.wantErr)
			}
			if strings.Contains(stdout.String(), "omitted") || !strings.Contains(stdout.String(), "Context was compacted.") {
				t.Fatalf("stdout=%q", stdout.String())
			}
		})
	}
}
