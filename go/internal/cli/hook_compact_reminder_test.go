package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
)

// omittedReminders returns the reasons compact starts left under root.
func omittedReminders(t *testing.T, root string) string {
	t.Helper()
	logs, err := filepath.Glob(filepath.Join(root, compactReminderLogs+"*.log"))
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for _, log := range logs {
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		text.Write(data)
	}
	return text.String()
}

type compactReminderWorld struct {
	root     home.Root
	store    *storage.Storage
	binding  core.Binding
	probe    core.EndpointProbe
	provider core.DriverName
	payload  []byte
	waited   time.Duration // by the last start, in virtual time
}

func newCompactReminderWorld(t *testing.T, provider core.DriverName) *compactReminderWorld {
	t.Helper()
	const id, session = "11111111-0000-4000-8000-000000000000", "22222222-2222-4222-8222-222222222222"
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(dir, ".claude"))
	t.Setenv("CODEX_HOME", filepath.Join(dir, ".codex"))
	installTurnEndHook(t, &cliProcessWorld{executable: "/fixture/" + flavor.Binary}, string(provider), dir)
	path, record := filepath.Join(dir, ".claude", "projects", "fixture", session+".jsonl"), `{"type":"system","subtype":"compact_boundary"}`
	if provider == core.DriverCodex {
		path, record = filepath.Join(dir, ".codex", "sessions", "rollout-test-"+session+".jsonl"), `{"type":"compacted","payload":{}}`
	}
	writeFixture(t, path, record+"\n")
	payload, err := json.Marshal(map[string]string{"transcript_path": path})
	if err != nil {
		t.Fatal(err)
	}
	w := &compactReminderWorld{root: storagetest.Seed(t, filepath.Join(dir, "state")), provider: provider, payload: payload}
	w.store, err = storage.Open(t.Context(), w.root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.store.Close() })
	start := "pane-start"
	reservation := core.BindingReservation{
		Target: core.Binding{ID: "33333333-0000-4000-8000-000000000000", IdentityID: id, PaneID: "%1", PanePID: 789, PaneIncarnation: &start,
			Server: core.ServerEvidence{Host: "tmux", ID: "server-id", Socket: "/tmp/go-fixture.sock", PID: 456, StartTime: "server-start"}},
		Publisher: core.ProcessIncarnation{PID: 123, StartIdentity: "publisher-start"}, CreatedAtMs: 2000, ExpiresAtMs: 3000,
	}
	write := func(fn func(ports.StoreTx) error) {
		t.Helper()
		if err := w.store.Write(t.Context(), fn); err != nil {
			t.Fatal(err)
		}
	}
	write(func(tx ports.StoreTx) error {
		if err := tx.Identities().Insert(core.Identity{ID: id, Name: "Reader", CanonicalName: "reader", Lifetime: core.LifetimeSaved}, 1000); err != nil {
			return err
		}
		_, err := tx.Bindings().Reserve(reservation, nil)
		return err
	})
	write(func(tx ports.StoreTx) error {
		_, err := tx.Bindings().Activate(reservation, nil, 2100)
		return err
	})
	world := &cliProcessWorld{t: t, ctx: t.Context(), database: w.root.Database}
	world.mutate("UPDATE bindings SET runtime_pid=20,runtime_start_identity='start',runtime_state='running',observed_provider_session_id='"+session+"'",
		"INSERT INTO orchestration_leads(identity_id) VALUES ('"+id+"')")
	write(func(tx ports.StoreTx) error {
		_, err := tx.Rooms().Put("44444444-0000-4000-8000-000000000000", core.RoomWrite{Name: "rules", MemberIDs: []core.IdentityID{id}})
		return err
	})
	rule := core.DigestRuleInput{Team: "rules", Id: "inbox", IfRevision: new(uint64), Reason: "review", Rule: &core.DigestRule{Mode: "enforce",
		Trigger: core.DigestRuleTrigger{Kind: "discipline", Mode: "compact"}, Output: core.DigestRuleOutput{Prompt: "Check the inbox."}}}
	if _, err := w.store.DigestRules(t.Context(), "set", rule, id, 9000); err != nil {
		t.Fatal(err)
	}
	if err := w.store.Read(t.Context(), func(tx ports.StoreTx) error {
		binding, err := tx.Bindings().FindByIdentity(id)
		if err == nil {
			w.binding = *binding
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	marker := w.binding.Marker(core.Identity{ID: id, Name: "Reader", CanonicalName: "reader", Lifetime: core.LifetimeSaved})
	w.probe = core.EndpointProbe{State: core.EndpointProbeLive, Server: w.binding.Server,
		Panes: []core.PaneObservation{{ID: "%1", PID: 789, Incarnation: &start, Marker: &marker}}}
	return w
}

// start runs one compact start on a virtual clock. Real work takes no virtual
// time, so only at can spend the budget.
func (w *compactReminderWorld) start(t *testing.T, at func(step string)) string {
	t.Helper()
	var text string
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), hookBudget-hookParentReserve)
		defer cancel()
		ctx, budget := withHookBudget(ctx)
		budget.provider, budget.payload = w.provider, w.payload
		encoded, ok := hookStartContext(ctx, w.root, w.binding, *w.binding.Session.ProviderSessionID, w.probe, true)
		if !ok {
			t.Fatal("compact context unavailable")
		}
		began := time.Now()
		report := application{reminderStep: at}.giveCompactReminders(ctx, w.root, budget, hookRun{report: hookReport{context: encoded}}, false)
		w.waited = time.Since(began)
		text = hookContext(t, report.(hookReport).context)
	})
	if !strings.Contains(text, "Context was compacted.") {
		t.Fatalf("lost the notes line: %q", text)
	}
	return text
}

func TestCompactReminderSurvivesEachLateStep(t *testing.T) {
	const line = "Reminder: Check the inbox.\n"
	for _, provider := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		for _, tc := range []struct {
			name, step, reason string
			spend              time.Duration
		}{
			{"hook budget", "budget", "step=budget reason=deadline", hookBudget - hookParentReserve - hookCommitReserve + time.Millisecond},
			{"transcript", "transcript", "step=transcript reason=deadline", compactReminderLimit + time.Millisecond},
			{"open", "open", "step=open reason=deadline", compactReminderLimit + time.Millisecond},
			{"claim", "claim", "step=claim reason=deadline", compactReminderLimit + time.Millisecond},
			{"after the claim", "publish", "", hookBudget},
		} {
			t.Run(string(provider)+"/"+tc.name, func(t *testing.T) {
				w := newCompactReminderWorld(t, provider)
				first := w.start(t, func(step string) {
					if step == tc.step {
						time.Sleep(tc.spend)
					}
				})
				logs := omittedReminders(t, w.root.Dir)
				given := tc.reason == ""
				if strings.Contains(first, line) != given {
					t.Fatalf("late start %q, log %q", first, logs)
				}
				want := ""
				if !given {
					want = "compact_reminder=omitted " + tc.reason + " driver=" + string(provider) + " identity=" + string(w.binding.IdentityID) + "\n"
				}
				if logs != want {
					t.Fatalf("log %q, want %q", logs, want)
				}
				if next := w.start(t, nil); strings.Contains(next, line) == given {
					t.Fatalf("next start %q, given before: %t", next, given)
				}
				if again := w.start(t, nil); strings.Contains(again, line) {
					t.Fatalf("repeated reminder: %q", again)
				}
			})
		}
	}
}

func TestCompactReminderWaitsForStoreInsideItsLimit(t *testing.T) {
	const line = "Reminder: Check the inbox.\n"
	for _, provider := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		t.Run(string(provider)+"/unavailable", func(t *testing.T) {
			w := newCompactReminderWorld(t, provider)
			moved := w.root.Database + ".moved"
			first := w.start(t, func(step string) {
				if step == "open" {
					if err := os.Rename(w.root.Database, moved); err != nil {
						t.Error(err)
					}
				}
			})
			if err := os.Rename(moved, w.root.Database); err != nil {
				t.Fatal(err)
			}
			if logs := omittedReminders(t, w.root.Dir); strings.Contains(first, line) || !strings.Contains(logs, "step=open reason=absent") {
				t.Fatalf("start %q, log %q", first, logs)
			}
			if next := w.start(t, nil); strings.Count(next, line) != 1 {
				t.Fatalf("lost reminder: %q", next)
			}
		})
		for _, held := range []bool{false, true} {
			name := "/writer leaves"
			if held {
				name = "/writer stays"
			}
			t.Run(string(provider)+name, func(t *testing.T) {
				w := newCompactReminderWorld(t, provider)
				holding, released, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
				// Waiting for the outside writer also stops the virtual clock.
				release := sync.OnceFunc(func() {
					close(released)
					if err := <-done; err != nil {
						t.Error(err)
					}
				})
				defer release()
				go func() {
					done <- w.store.Write(context.Background(), func(ports.StoreTx) error {
						close(holding)
						<-released
						return nil
					})
				}()
				<-holding
				first := w.start(t, func(step string) {
					if step == "claim" && !held {
						time.AfterFunc(compactReminderLimit/2, release)
					}
				})
				logs := omittedReminders(t, w.root.Dir)
				release()
				if held {
					// The limit and SQLite's own wait can end at the same instant.
					reason := strings.Contains(logs, "step=claim reason=deadline") || strings.Contains(logs, "step=claim reason=busy")
					if strings.Contains(first, line) || !reason || w.waited > compactReminderLimit {
						t.Fatalf("start %q after %v, log %q", first, w.waited, logs)
					}
					first = w.start(t, nil)
				}
				if strings.Count(first, line) != 1 {
					t.Fatalf("lost reminder: %q, log %q", first, logs)
				}
			})
		}
	}
}

// A discarded callback, such as one whose badge refresh spent the budget,
// must not use up the reminder.
func TestCompactReminderNotSpentByDiscardedContext(t *testing.T) {
	w := newCompactReminderWorld(t, core.DriverClaude)
	for _, spent := range []bool{true, false} {
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		ctx, budget := withHookBudget(ctx)
		budget.provider, budget.payload = w.provider, w.payload
		if encoded, ok := hookStartContext(ctx, w.root, w.binding, *w.binding.Session.ProviderSessionID, w.probe, true); !ok || encoded == "" {
			t.Fatal("compact context unavailable")
		}
		failed := hookRun{report: codexHookReport{}, failed: true}
		if got := (application{}).giveCompactReminders(ctx, w.root, budget, failed, spent); got != failed.report {
			t.Fatalf("discarded report became %+v", got)
		}
	}
	logs := omittedReminders(t, w.root.Dir)
	if !strings.Contains(logs, "step=budget reason=deadline") || !strings.Contains(logs, "step=context reason=unavailable") {
		t.Fatalf("log %q", logs)
	}
	if text := w.start(t, nil); strings.Count(text, "Reminder: Check the inbox.\n") != 1 {
		t.Fatalf("lost reminder: %q", text)
	}
}
