package cli

import (
	"bytes"
	"context"
	"database/sql"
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
	"github.com/tmt-ninja/tmt/go/internal/ports"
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

func TestReminderCompactProcess(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
				w.env["TMT_HOOK_DEBUG"] = "1"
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
						elapsed := "nil"
						if r.ElapsedMs != nil {
							elapsed = fmt.Sprintf("%.2fms", *r.ElapsedMs)
						}
						t.Fatalf("step %d elapsed=%s stderr=%q context %q", i, elapsed, r.Stderr, text)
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

type controlledTimeoutCtx struct {
	context.Context
	deadline time.Time
	done     chan struct{}
	err      error
}

func newControlledTimeoutCtx(parent context.Context, deadline time.Time) (*controlledTimeoutCtx, func(error)) {
	c := &controlledTimeoutCtx{Context: parent, deadline: deadline, done: make(chan struct{})}
	return c, func(err error) {
		if c.err == nil {
			c.err = err
			close(c.done)
		}
	}
}

func (c *controlledTimeoutCtx) Deadline() (time.Time, bool) { return c.deadline, true }
func (c *controlledTimeoutCtx) Done() <-chan struct{}       { return c.done }
func (c *controlledTimeoutCtx) Err() error                  { return c.err }

type faultReminderStore struct {
	compactReminderStore
	write func(context.Context, core.Binding, core.DriverName, string, int, uint64) (string, bool, error)
}

func (f faultReminderStore) DigestCompaction(ctx context.Context, b core.Binding, driver core.DriverName, event string, remaining int, now uint64) (string, bool, error) {
	if f.write != nil {
		return f.write(ctx, b, driver, event, remaining, now)
	}
	return f.compactReminderStore.DigestCompaction(ctx, b, driver, event, remaining, now)
}

func seedCompactReminderFixture(t *testing.T, driver core.DriverName) (home.Root, core.Binding, *storage.Storage) {
	t.Helper()
	root := storagetest.Seed(t, filepath.Join(t.TempDir(), "state"))
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	leadID := core.IdentityID("11111111-1111-4111-8111-111111111111")
	seatID := core.IdentityID("22222222-2222-4222-8222-222222222222")
	roomID := core.RoomID("33333333-3333-4333-8333-333333333333")
	bindingID := core.BindingID("44444444-4444-4444-8444-444444444444")
	const session = "55555555-5555-4555-8555-555555555555"
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.ExecContext(t.Context(), `
		INSERT INTO identities(id, name, canonical_name, lifetime, created_at, updated_at) VALUES
			(?, 'Lead', 'lead', 'saved', '1000', '1000'),
			(?, 'Reader', 'reader', 'saved', '1000', '1000');
		INSERT INTO identity_metadata(identity_id, key, value) VALUES (?, 'user', 'true');
		INSERT INTO office_meeting_rooms(room_id, name, revision) VALUES (?, 'rules', 1);
		INSERT INTO office_meeting_members(room_id, identity_id) VALUES (?, ?), (?, ?);
		INSERT INTO orchestration_leads(identity_id) VALUES (?);
		INSERT INTO bindings(id, identity_id, transport, pane_id, server_id, socket_path, server_pid, server_start_time,
			pane_pid, bound_at, last_verified_at, runtime_state, runtime_pid, runtime_start_identity, observed_provider_session_id)
		VALUES (?, ?, 'tmux', '%1', 'srv', '/tmp/sock', 10, 's', 20, '1000', '1000', 'running', 20, 'p', ?);
	`, leadID, seatID, leadID, roomID, roomID, leadID, roomID, seatID, leadID, bindingID, seatID, session); err != nil {
		t.Fatal(err)
	}
	rev := uint64(0)
	q := core.DigestRuleInput{
		Team: "rules", Id: "inbox", IfRevision: &rev, Reason: "review",
		Rule: &core.DigestRule{
			Mode:    "enforce",
			Trigger: core.DigestRuleTrigger{Kind: "discipline", Mode: "compact"},
			Output:  core.DigestRuleOutput{Prompt: "Check the inbox."},
		},
	}
	if _, err := store.DigestRulesAs(t.Context(), "set", q, storage.RuleActor{ID: leadID, LocalHuman: true}, 2000); err != nil {
		t.Fatal(err)
	}
	var binding core.Binding
	if err := store.Read(t.Context(), func(tx ports.StoreTx) error {
		b, err := tx.Bindings().FindByIdentity(seatID)
		if err != nil {
			return err
		}
		binding = *b
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	_ = driver
	return root, binding, store
}

func TestCompactReminderOmissionAndRecovery(t *testing.T) {
	const wantLine = "Reminder: Check the inbox.\n"
	baseTime := time.Unix(1_800_000_000, 0)
	saved := compactReminderDeps
	t.Cleanup(func() { compactReminderDeps = saved })

	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		t.Run(string(driver), func(t *testing.T) {
			payload := []byte(`{"transcript_path":"/tmp/session.jsonl"}`)

			cases := []struct {
				name       string
				wantDiag   string
				setupFault func(root home.Root, boundaryVal *uint64, openCalls *int)
				nowOffset  time.Duration
				primeInit  bool
			}{
				{
					name:      "budget reserve",
					wantDiag:  flavor.Binary + ": compact reminder omitted budget reserve\n",
					nowOffset: 950 * time.Millisecond, // only 50ms left before 1s deadline (< 100ms reserve)
					setupFault: func(root home.Root, boundaryVal *uint64, openCalls *int) {
						compactReminderDeps.openStore = func(ctx context.Context, r home.Root, wait time.Duration) (compactReminderStore, error) {
							*openCalls++
							return saved.openStore(ctx, r, wait)
						}
					},
				},
				{
					name:     "boundary timeout",
					wantDiag: flavor.Binary + ": compact reminder omitted boundary timeout\n",
					setupFault: func(root home.Root, boundaryVal *uint64, openCalls *int) {
						var trip func(error)
						compactReminderDeps.withTimeout = func(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
							if d != compactReminderBudget {
								t.Fatalf("timeout = %v, want %v", d, compactReminderBudget)
							}
							c, fail := newControlledTimeoutCtx(parent, baseTime.Add(d))
							trip = fail
							return c, func() { fail(context.Canceled) }
						}
						compactReminderDeps.boundary = func(d core.DriverName) func(context.Context, home.Root, string, string) uint64 {
							return func(ctx context.Context, _ home.Root, _, _ string) uint64 {
								trip(context.DeadlineExceeded)
								return 0
							}
						}
						compactReminderDeps.openStore = func(ctx context.Context, r home.Root, wait time.Duration) (compactReminderStore, error) {
							*openCalls++
							return saved.openStore(ctx, r, wait)
						}
					},
				},
				{
					name:     "store-open timeout",
					wantDiag: flavor.Binary + ": compact reminder omitted store-open timeout\n",
					setupFault: func(root home.Root, boundaryVal *uint64, openCalls *int) {
						compactReminderDeps.openStore = func(ctx context.Context, r home.Root, wait time.Duration) (compactReminderStore, error) {
							*openCalls++
							return nil, context.DeadlineExceeded
						}
					},
				},
				{
					name:     "store-open missing",
					wantDiag: flavor.Binary + ": compact reminder omitted store-open missing\n",
					setupFault: func(root home.Root, boundaryVal *uint64, openCalls *int) {
						compactReminderDeps.openStore = func(ctx context.Context, r home.Root, wait time.Duration) (compactReminderStore, error) {
							*openCalls++
							return nil, nil
						}
					},
				},
				{
					name:     "store-open io error",
					wantDiag: flavor.Binary + ": compact reminder omitted store-open io\n",
					setupFault: func(root home.Root, boundaryVal *uint64, openCalls *int) {
						compactReminderDeps.openStore = func(ctx context.Context, r home.Root, wait time.Duration) (compactReminderStore, error) {
							*openCalls++
							return nil, &os.PathError{Op: "open", Path: "/private/secret.db", Err: os.ErrPermission}
						}
					},
				},
				{
					name:     "store-write timeout",
					wantDiag: flavor.Binary + ": compact reminder omitted store-write timeout\n",
					setupFault: func(root home.Root, boundaryVal *uint64, openCalls *int) {
						compactReminderDeps.openStore = func(ctx context.Context, r home.Root, wait time.Duration) (compactReminderStore, error) {
							*openCalls++
							realStore, err := saved.openStore(ctx, r, wait)
							if err != nil {
								return nil, err
							}
							return faultReminderStore{
								compactReminderStore: realStore,
								write: func(_ context.Context, b core.Binding, drv core.DriverName, ev string, rem int, now uint64) (string, bool, error) {
									expired, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
									defer cancel()
									return realStore.DigestCompaction(expired, b, drv, ev, rem, now)
								},
							}, nil
						}
					},
				},
				{
					name:      "boundary none after initial",
					wantDiag:  flavor.Binary + ": compact reminder omitted boundary none\n",
					primeInit: true,
					setupFault: func(root home.Root, boundaryVal *uint64, openCalls *int) {
						*boundaryVal = 0
					},
				},
			}

			for _, tc := range cases {
				t.Run(tc.name, func(t *testing.T) {
					root, binding, _ := seedCompactReminderFixture(t, driver)
					boundaryVal := uint64(512)
					openCalls := 0

					resetHealthy := func() {
						compactReminderDeps = saved
						compactReminderDeps.now = func() time.Time { return baseTime }
						compactReminderDeps.withTimeout = func(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
							c, fail := newControlledTimeoutCtx(parent, baseTime.Add(d))
							return c, func() { fail(context.Canceled) }
						}
						compactReminderDeps.boundary = func(d core.DriverName) func(context.Context, home.Root, string, string) uint64 {
							if d != core.DriverClaude && d != core.DriverCodex {
								return nil
							}
							return func(context.Context, home.Root, string, string) uint64 { return boundaryVal }
						}
					}

					call := func(now time.Time, body []byte) (string, string) {
						ctx, cancel := context.WithDeadline(t.Context(), baseTime.Add(time.Second))
						defer cancel()
						ctx, state := withHookBudget(ctx)
						state.provider = driver
						state.payload = body
						compactReminderDeps.now = func() time.Time { return now }
						extra := compactReminders(ctx, root, binding, true, hookContextLimit)
						return extra, state.reminderDiagnostic
					}

					if tc.primeInit {
						resetHealthy()
						if got, diag := call(baseTime, []byte(`{}`)); got != wantLine || diag != "" {
							t.Fatalf("prime initial = %q diag=%q", got, diag)
						}
					}

					resetHealthy()
					tc.setupFault(root, &boundaryVal, &openCalls)
					extra, diag := call(baseTime.Add(tc.nowOffset), payload)
					if extra != "" || diag != tc.wantDiag {
						t.Fatalf("faulted attempt = %q diag=%q, want empty and %q", extra, diag, tc.wantDiag)
					}
					if strings.Contains(diag, "/private/secret.db") {
						t.Fatalf("diagnostic leaked path: %q", diag)
					}
					if (tc.name == "budget reserve" || tc.name == "boundary timeout") && openCalls != 0 {
						t.Fatalf("%s opened store %d times, want 0", tc.name, openCalls)
					}

					// Next compact start of the same session & boundary delivers once.
					boundaryVal = 512
					resetHealthy()
					extra, diag = call(baseTime, payload)
					if extra != wantLine || diag != "" {
						t.Fatalf("recovery attempt = %q diag=%q, want %q and empty", extra, diag, wantLine)
					}

					// Repeating the same compaction boundary never repeats the reminder.
					extra, diag = call(baseTime, payload)
					if extra != "" || diag != "" {
						t.Fatalf("repeat attempt = %q diag=%q, want empty", extra, diag)
					}
				})
			}
		})
	}
}

func TestCompactReminderPostRenderFailureDoesNotLoseReminder(t *testing.T) {
	saved := compactReminderDeps
	t.Cleanup(func() { compactReminderDeps = saved })
	baseTime := time.Unix(1_800_000_000, 0)

	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		t.Run(string(driver), func(t *testing.T) {
			root, binding, _ := seedCompactReminderFixture(t, driver)
			compactReminderDeps = saved
			compactReminderDeps.now = func() time.Time { return baseTime }
			compactReminderDeps.boundary = func(d core.DriverName) func(context.Context, home.Root, string, string) uint64 {
				return func(context.Context, home.Root, string, string) uint64 { return 777 }
			}
			// verifiedContextText must render the base context without committing
			// digest_rule_events, so a post-render binding check failure cannot lose
			// the reminder for this boundary.
			live, cancelLive := context.WithDeadline(t.Context(), baseTime.Add(time.Second))
			defer cancelLive()
			live, liveState := withHookBudget(live)
			liveState.provider = driver
			liveState.payload = []byte(`{"transcript_path":"/tmp/session.jsonl"}`)
			snapshot, err := storage.ReadCallerContext(t.Context(), root, binding.EndpointKey(), 2000)
			if err != nil || snapshot == nil {
				t.Fatalf("read caller context: %v %v", snapshot, err)
			}
			rendered, err := verifiedContextText(live, root, *snapshot, true)
			if err != nil || !strings.Contains(rendered, "Context was compacted.") || strings.Contains(rendered, "Reminder: Check the inbox.") {
				t.Fatalf("verifiedContextText committed reminder before post-render check: err=%v text=%q", err, rendered)
			}

			// Now hookStartContextTextWithSession verifies after and delivers the reminder once.
			marker := binding.Marker(snapshot.Identity)
			probe := core.EndpointProbe{
				Server: binding.Server,
				State:  core.EndpointProbeLive,
				Panes:  []core.PaneObservation{{ID: binding.PaneID, PID: 20, Marker: &marker}},
			}
			text, ok := hookStartContextTextWithSession(live, root, binding, *binding.Session.ProviderSessionID, probe, true, &binding.Session)
			if !ok || !strings.Contains(text, "Context was compacted.") || strings.Count(text, "Reminder: Check the inbox.") != 1 || liveState.reminderDiagnostic != "" {
				t.Fatalf("recovery start context ok=%v diag=%q text=%q", ok, liveState.reminderDiagnostic, text)
			}
			// Repeating hookStartContextTextWithSession for the same boundary does not repeat the reminder.
			again, ok := hookStartContextTextWithSession(live, root, binding, *binding.Session.ProviderSessionID, probe, true, &binding.Session)
			if !ok || !strings.Contains(again, "Context was compacted.") || strings.Contains(again, "Reminder: Check the inbox.") {
				t.Fatalf("repeat start context ok=%v text=%q", ok, again)
			}
		})
	}
}

func TestCompactReminderOtherProvidersAndDebugGating(t *testing.T) {
	saved := compactReminderDeps
	t.Cleanup(func() { compactReminderDeps = saved })
	openCalls := 0
	compactReminderDeps.openStore = func(ctx context.Context, r home.Root, wait time.Duration) (compactReminderStore, error) {
		openCalls++
		return saved.openStore(ctx, r, wait)
	}
	baseTime := time.Unix(1_800_000_000, 0)
	compactReminderDeps.now = func() time.Time { return baseTime }
	root, binding, _ := seedCompactReminderFixture(t, core.DriverClaude)

	for _, driver := range []core.DriverName{"pi", core.DriverAgy, core.DriverGemini} {
		ctx, cancel := context.WithDeadline(t.Context(), baseTime.Add(time.Second))
		ctx, state := withHookBudget(ctx)
		state.provider = driver
		state.payload = []byte(`{"transcript_path":"/tmp/session.jsonl"}`)
		got := compactReminders(ctx, root, binding, true, hookContextLimit)
		cancel()
		if got != "" || state.reminderDiagnostic != "" {
			t.Fatalf("%s: got=%q diag=%q", driver, got, state.reminderDiagnostic)
		}
	}
	if openCalls != 0 {
		t.Fatalf("unsupported providers opened store %d times", openCalls)
	}

	var stderr bytes.Buffer
	writeHookReminderDiagnostic(&stderr, "")
	if stderr.Len() != 0 {
		t.Fatalf("empty diagnostic wrote %q", stderr.String())
	}
	writeHookReminderDiagnostic(&stderr, flavor.Binary+": compact reminder omitted store-open timeout\n")
	if got, want := stderr.String(), flavor.Binary+": compact reminder omitted store-open timeout\n"; got != want {
		t.Fatalf("stderr = %q, want %q", got, want)
	}
}
