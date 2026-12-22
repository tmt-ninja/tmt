package cli

import (
	"bytes"
	"context"
	"database/sql"
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

const (
	compactFixtureLine    = "Reminder: Check the inbox."
	compactFixtureSession = "33333333-3333-4333-8333-333333333333"
)

// compactFixture is a running, bound session whose room has one compact rule.
func compactFixture(t *testing.T) (home.Root, core.Binding) {
	t.Helper()
	root := callerSessionRoot(t)
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, statement := range []string{
		"UPDATE bindings SET runtime_state='running',runtime_pid=20,runtime_start_identity='start',observed_provider_session_id='" + compactFixtureSession + "'",
		"INSERT INTO orchestration_leads(identity_id) VALUES ('" + string(callerSessionOwner) + "')",
	} {
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.Write(t.Context(), func(tx ports.StoreTx) error {
		_, err := tx.Rooms().Put("44444444-4444-4444-8444-444444444444", core.RoomWrite{Name: "rules", MemberIDs: []core.IdentityID{callerSessionOwner}})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	q := core.DigestRuleInput{Team: "rules", Id: "a", IfRevision: new(uint64), Reason: "review", Rule: &core.DigestRule{Mode: "enforce",
		Trigger: core.DigestRuleTrigger{Kind: "discipline", Mode: "compact"}, Output: core.DigestRuleOutput{Prompt: "Check the inbox."}}}
	if _, err := store.DigestRules(t.Context(), "set", q, callerSessionOwner, 9000); err != nil {
		t.Fatal(err)
	}
	return root, mustCallerSessionBinding(t, root)
}

// stalledStore spends the clock on either side of the reminder transaction.
type stalledStore struct {
	compactStore
	before, after func()
}

func (s stalledStore) DigestCompaction(ctx context.Context, b core.Binding, driver core.DriverName, event string, remaining int, now uint64) (string, error) {
	s.before()
	defer s.after()
	return s.compactStore.DigestCompaction(ctx, b, driver, event, remaining, now)
}

// runCompactStart runs the reminder steps of one compact start at boundary.
// stall maps a step to the work that delays it.
func runCompactStart(t *testing.T, root home.Root, b core.Binding, driver core.DriverName, boundary uint64,
	budget time.Duration, stall map[string]func(),
) string {
	t.Helper()
	at := func(step string) {
		if stall[step] != nil {
			stall[step]()
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), budget)
	defer cancel()
	state := &hookBudgetState{provider: driver, payload: []byte(`{"transcript_path":"/transcript"}`),
		compact: &compactStart{root: root, binding: b, text: "Context was compacted.\n"}}
	base := hookReport{context: encodeHookContext(state.compact.text)}
	report := state.addCompactReminders(ctx, base, false, compactSteps{
		boundary: func(context.Context, home.Root, string, string) uint64 { at("transcript"); return boundary },
		open: func(ctx context.Context, root home.Root, wait time.Duration) (compactStore, error) {
			at("open")
			store, err := openCompactStore(ctx, root, wait)
			if err != nil {
				return nil, err
			}
			return stalledStore{store, func() { at("record") }, func() { at("recorded") }}, nil
		},
	})
	text := hookContext(t, report.(hookReport).context)
	if !strings.HasPrefix(text, state.compact.text) {
		t.Fatalf("the context was lost: %q", text)
	}
	return text
}

func compactOmissions(t *testing.T, root home.Root) []compactOmission {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root.Dir, compactOmissionLog))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	var omissions []compactOmission
	for line := range bytes.Lines(data) {
		var omission compactOmission
		if err := json.Unmarshal(line, &omission); err != nil {
			t.Fatalf("omission %q: %v", line, err)
		}
		omissions = append(omissions, omission)
	}
	return omissions
}

// holdCompactWriter takes the write lock and returns its release.
func holdCompactWriter(t *testing.T, root home.Root) func() {
	t.Helper()
	db, err := sql.Open("sqlite", root.Database)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.Conn(t.Context())
	if err == nil {
		_, err = conn.ExecContext(t.Context(), "BEGIN IMMEDIATE")
	}
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		_, err := conn.ExecContext(context.Background(), "ROLLBACK")
		if err := errors.Join(err, conn.Close(), db.Close()); err != nil {
			t.Error(err)
		}
	}
}

// Every step that can run out of time leaves the reminder for the next
// compact start of the same boundary, which gives it once. The bubble's clock
// moves only when a step sleeps, so the machine's load cannot decide a case.
func TestCompactReminderSurvivesEachLateStep(t *testing.T) {
	const stall = compactReminderBudget + time.Millisecond
	late := func() { time.Sleep(stall) }
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		for _, tc := range []struct {
			name, step string
			budget     time.Duration
			stall      map[string]func()
		}{
			{"window", "window", hookCommitReserve, nil},
			{"transcript", "transcript", hookBudget, map[string]func(){"transcript": late}},
			{"open", "open", hookBudget, map[string]func(){"open": late}},
			{"record", "record", hookBudget, map[string]func(){"record": late}},
		} {
			t.Run(string(driver)+"/"+tc.name, func(t *testing.T) {
				root, binding := compactFixture(t)
				synctest.Test(t, func(t *testing.T) {
					started := time.Now()
					if text := runCompactStart(t, root, binding, driver, 7, tc.budget, tc.stall); strings.Contains(text, compactFixtureLine) {
						t.Fatalf("a late %s step still gave the reminder", tc.step)
					}
					if spent := time.Since(started); spent > stall {
						t.Fatalf("the reminder took %v beyond its late step", spent)
					}
					omissions := compactOmissions(t, root)
					if len(omissions) != 1 || omissions[0].Step != tc.step || omissions[0].Reason != "deadline" || omissions[0].Driver != driver ||
						omissions[0].Session != compactFixtureSession || omissions[0].Identity != binding.IdentityID {
						t.Fatalf("omissions = %+v", omissions)
					}
					for i, want := range []int{1, 0} {
						if text := runCompactStart(t, root, binding, driver, 7, hookBudget, nil); strings.Count(text, compactFixtureLine) != want {
							t.Fatalf("start %d after the omission = %q, want %d reminders", i+1, text, want)
						}
					}
					if got := compactOmissions(t, root); len(got) != 1 {
						t.Fatalf("a repeated start was logged as an omission: %+v", got)
					}
				})
			})
		}
		t.Run(string(driver)+"/late after the record", func(t *testing.T) {
			root, binding := compactFixture(t)
			synctest.Test(t, func(t *testing.T) {
				for i, want := range []int{1, 0} {
					if text := runCompactStart(t, root, binding, driver, 7, hookBudget, map[string]func(){"recorded": late}); strings.Count(text, compactFixtureLine) != want {
						t.Fatalf("start %d = %q, want %d reminders", i+1, text, want)
					}
				}
			})
		})
	}
}

// A start without a boundary whose key already served a reminder says why it
// got none. A start with no rule and a repeated boundary stay silent.
func TestCompactReminderLogsOnlyAUsedStartWithoutBoundary(t *testing.T) {
	for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		for _, tc := range []struct {
			name     string
			boundary uint64
			rule     bool
			logged   int
		}{
			{"used start without a boundary", 0, true, 1},
			{"served boundary", 7, true, 0},
			{"no rule", 0, false, 0},
		} {
			t.Run(string(driver)+"/"+tc.name, func(t *testing.T) {
				root, binding := compactFixture(t)
				want := 1
				if !tc.rule {
					want = 0
					deleteCompactRule(t, root)
				}
				synctest.Test(t, func(t *testing.T) {
					for i, reminders := range []int{want, 0} {
						if text := runCompactStart(t, root, binding, driver, tc.boundary, hookBudget, nil); strings.Count(text, compactFixtureLine) != reminders {
							t.Fatalf("start %d = %q, want %d reminders", i+1, text, reminders)
						}
					}
				})
				got := compactOmissions(t, root)
				if len(got) != tc.logged || tc.logged == 1 && (got[0].Step != "boundary" || got[0].Reason != storage.ErrCompactStartUsed.Error() || got[0].Driver != driver) {
					t.Fatalf("omissions = %+v", got)
				}
			})
		}
	}
}

func deleteCompactRule(t *testing.T, root home.Root) {
	t.Helper()
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	revision := uint64(1)
	q := core.DigestRuleInput{Team: "rules", Id: "a", IfRevision: &revision, Reason: "review"}
	if _, err := store.DigestRules(t.Context(), "delete", q, callerSessionOwner, 9500); err != nil {
		t.Fatal(err)
	}
}

// Another writer that finishes inside the reminder's own deadline costs
// nothing. One that does not is an omission at exactly that deadline.
func TestCompactReminderWaitsForAWriterWithinItsBudget(t *testing.T) {
	root, binding := compactFixture(t)
	synctest.Test(t, func(t *testing.T) {
		release := holdCompactWriter(t, root)
		time.AfterFunc(compactReminderBudget/5, release)
		if text := runCompactStart(t, root, binding, core.DriverClaude, 7, hookBudget, nil); strings.Count(text, compactFixtureLine) != 1 {
			t.Fatalf("a short write lost the reminder: %q, %+v", text, compactOmissions(t, root))
		}
		release = holdCompactWriter(t, root)
		started := time.Now()
		text := runCompactStart(t, root, binding, core.DriverClaude, 8, hookBudget, nil)
		spent := time.Since(started)
		release()
		omissions := compactOmissions(t, root)
		if strings.Contains(text, compactFixtureLine) || spent != compactReminderBudget || len(omissions) != 1 ||
			omissions[0].Step != "record" || omissions[0].Reason != "deadline" {
			t.Fatalf("held writer: %q after %v, %+v", text, spent, omissions)
		}
		if text := runCompactStart(t, root, binding, core.DriverClaude, 8, hookBudget, nil); strings.Count(text, compactFixtureLine) != 1 {
			t.Fatalf("the reminder was lost: %q", text)
		}
	})
}

// Without a usable store the context is published alone and the log says why.
func TestCompactReminderWithoutAStore(t *testing.T) {
	root, binding := compactFixture(t)
	moved := root.Database + ".moved"
	for _, tc := range []struct {
		reason string
		block  func() error
	}{
		{"no store", func() error { return nil }},
		{"capture database is not a regular file", func() error { return os.Mkdir(root.Database, 0700) }},
	} {
		if err := errors.Join(os.Rename(root.Database, moved), tc.block()); err != nil {
			t.Fatal(err)
		}
		text := runCompactStart(t, root, binding, core.DriverClaude, 7, hookBudget, nil)
		if err := os.Remove(root.Database); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if err := os.Rename(moved, root.Database); err != nil {
			t.Fatal(err)
		}
		omissions := compactOmissions(t, root)
		if last := omissions[len(omissions)-1]; strings.Contains(text, compactFixtureLine) || last.Step != "open" || last.Reason != tc.reason {
			t.Fatalf("%s: %q, %+v", tc.reason, text, omissions)
		}
	}
	synctest.Test(t, func(t *testing.T) {
		if text := runCompactStart(t, root, binding, core.DriverClaude, 7, hookBudget, nil); strings.Count(text, compactFixtureLine) != 1 {
			t.Fatalf("the reminder was lost: %q", text)
		}
	})
}

// A callback can still fail after it rendered the compact context. The
// reminder must not count as given by a context nobody received.
func TestCompactReminderSurvivesAnUnpublishedContext(t *testing.T) {
	root, binding := compactFixture(t)
	probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server, Panes: []core.PaneObservation{{ID: binding.PaneID,
		PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: new(binding.Marker(core.Identity{
			ID: binding.IdentityID, Name: "Direct", CanonicalName: "direct"}))}}}
	synctest.Test(t, func(t *testing.T) {
		start := func(failed bool) string {
			ctx, cancel := context.WithTimeout(t.Context(), hookBudget)
			defer cancel()
			ctx, state := withHookBudget(ctx)
			state.provider, state.payload = core.DriverClaude, []byte(`{}`)
			context, ok := hookStartContext(ctx, root, binding, compactFixtureSession, probe, true)
			if !ok {
				t.Fatal("no start context")
			}
			report := state.finishCompactStart(ctx, hookReport{context: context}, failed)
			return hookContext(t, report.(hookReport).context)
		}
		if text := start(true); strings.Contains(text, compactFixtureLine) {
			t.Fatalf("a failed callback took the reminder: %q", text)
		}
		if got := compactOmissions(t, root); len(got) != 1 || got[0].Step != "context" {
			t.Fatalf("omissions = %+v", got)
		}
		for i, want := range []int{1, 0} {
			if text := start(false); strings.Count(text, compactFixtureLine) != want {
				t.Fatalf("start %d = %q, want %d reminders", i+1, text, want)
			}
		}
	})
}

func TestCompactOmissionLogStaysBounded(t *testing.T) {
	root, binding := compactFixture(t)
	path := filepath.Join(root.Dir, compactOmissionLog)
	if err := os.WriteFile(path, bytes.Repeat([]byte("x"), compactOmissionLimit+1), 0600); err != nil {
		t.Fatal(err)
	}
	state := &hookBudgetState{provider: core.DriverClaude, compact: &compactStart{root: root, binding: binding}}
	state.noteCompactOmission("open", context.DeadlineExceeded)
	if got := compactOmissions(t, root); len(got) != 1 || got[0].Step != "open" {
		t.Fatalf("omissions = %+v", got)
	}
}
