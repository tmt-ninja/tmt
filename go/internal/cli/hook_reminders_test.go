package cli

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// stalledReminderStore runs out of the step's time inside the record.
type stalledReminderStore struct{ compactReminderStore }

func (stalledReminderStore) DigestCompaction(ctx context.Context, _ core.Binding, _ core.DriverName, _ string, _ int, _ uint64) (string, error) {
	<-ctx.Done()
	return "", ctx.Err()
}

func (stalledReminderStore) Close() error { return nil }

// Every step that can stop a compact start's reminder leaves it owed: the next
// compact start of the session gives it once, and the reason is kept on disk.
func TestCompactReminderStaysOwed(t *testing.T) {
	runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
		created := func(name string) string {
			id, ok := w.jsonCommand("identity", "create", name)["identity"].(map[string]any)["id"].(string)
			if !ok {
				t.Fatalf("no identity id for %s", name)
			}
			return id
		}
		lead, reader := created("Rule Lead"), created("Rule Reader")
		w.jsonCommand("room", "create", "rules")
		w.jsonCommand("room", "join", "rules", "--identity", "Rule Lead")
		w.jsonCommand("room", "join", "rules", "--identity", "Rule Reader")
		w.mutate("INSERT INTO orchestration_leads(identity_id) VALUES ('" + lead + "')")
		const session = "11111111-1111-4111-8111-111111111111"
		w.mutate(`INSERT INTO bindings(id,identity_id,transport,pane_id,server_id,socket_path,server_pid,server_start_time,
			pane_pid,bound_at,last_verified_at,runtime_pid,runtime_start_identity,observed_provider_session_id) VALUES ('77777777-7777-4777-8777-777777777777','` +
			reader + `','tmux','%1','server','/tmp/private-reminder',42,'start',43,'2100','2100',44,'start','` + session + `')`)
		root := home.Root{Dir: w.root, Database: w.database, Config: w.config}
		store, err := storage.Open(w.ctx, root)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		rule := core.DigestRuleInput{Team: "rules", Id: "a", IfRevision: new(uint64), Reason: "review", Rule: &core.DigestRule{Mode: "enforce", Trigger: core.DigestRuleTrigger{Kind: "discipline", Mode: "compact"}, Output: core.DigestRuleOutput{Prompt: "Check the inbox."}}}
		if _, err := store.DigestRules(w.ctx, "set", rule, core.IdentityID(lead), hookNowMs()); err != nil {
			t.Fatal(err)
		}
		var binding core.Binding
		if err := store.Read(w.ctx, func(tx ports.StoreTx) error {
			current, err := tx.Bindings().FindByIdentity(core.IdentityID(reader))
			if current != nil {
				binding = *current
			}
			return err
		}); err != nil || binding.ID == "" {
			t.Fatal(binding, err)
		}
		db, err := sql.Open("sqlite", w.database)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()

		const text = "Context was compacted.\n"
		const line = "Reminder: Check the inbox.\n"
		boundary := uint64(0)
		// finish is one compact start of the current boundary, at publication.
		finish := func(driver core.DriverName, budget time.Duration, steps compactReminderSteps, report output.Report) (string, time.Duration) {
			t.Helper()
			ctx, cancel := context.WithTimeout(w.ctx, budget)
			defer cancel()
			ctx, state := withHookBudget(ctx)
			state.provider, state.payload = driver, []byte(`{"transcript_path":"/transcript"}`)
			state.compaction = &compactStart{binding: binding, text: text}
			if steps.boundary == nil {
				steps.boundary = func(context.Context, home.Root, string, string) uint64 { return boundary }
			}
			started := time.Now()
			got := application{reminders: steps}.finishCompactReminders(ctx, root, report)
			published, _ := got.(hookReport)
			return published.context, time.Since(started)
		}
		logged := func() string {
			data, err := os.ReadFile(filepath.Join(w.root, compactReminderLog))
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			return string(data)
		}
		plain := hookReport{context: encodeHookContext(text)}
		given := encodeHookContext(text + line)
		for _, driver := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
			for _, tc := range []struct {
				name, step string
				budget     time.Duration
				steps      compactReminderSteps
				report     output.Report
				held       bool
			}{
				{name: "commit window", step: "budget", budget: hookCommitReserve},
				{name: "transcript read", step: "boundary", steps: compactReminderSteps{
					boundary: func(ctx context.Context, _ home.Root, _, _ string) uint64 { <-ctx.Done(); return 0 },
				}},
				{name: "store open", step: "open", steps: compactReminderSteps{
					open: func(ctx context.Context, _ home.Root) (compactReminderStore, error) {
						<-ctx.Done()
						return nil, ctx.Err()
					},
				}},
				{name: "store unavailable", step: "open", steps: compactReminderSteps{
					open: func(context.Context, home.Root) (compactReminderStore, error) { return nil, errors.New("cannot open") },
				}},
				{name: "record", step: "record", steps: compactReminderSteps{
					open: func(context.Context, home.Root) (compactReminderStore, error) { return stalledReminderStore{}, nil },
				}},
				{name: "other writer", step: "record", held: true},
				{name: "context discarded", step: "context", report: hookBudgetReport{}},
			} {
				t.Run(string(driver)+"/"+tc.name, func(t *testing.T) {
					boundary++
					if tc.budget == 0 {
						tc.budget = hookBudget
					}
					if tc.report == nil {
						tc.report = plain
					}
					var writer *sql.Conn
					if tc.held {
						if writer, err = db.Conn(w.ctx); err != nil {
							t.Fatal(err)
						}
						defer writer.Close()
						// Released early below; this covers a failed assertion.
						defer func() { _, _ = writer.ExecContext(context.Background(), "ROLLBACK") }()
						if _, err := writer.ExecContext(w.ctx, "BEGIN IMMEDIATE"); err != nil {
							t.Fatal(err)
						}
					}
					before := logged()
					got, took := finish(driver, tc.budget, tc.steps, tc.report)
					if strings.Contains(got, "Reminder:") {
						t.Fatalf("omitted step published %q", got)
					}
					entry := strings.TrimPrefix(logged(), before)
					if strings.Count(entry, "\n") != 1 || !strings.Contains(entry, "driver="+string(driver)+" session="+strconv.Quote(session)+" step="+tc.step+" ") {
						t.Fatalf("reason %q, want step %s", entry, tc.step)
					}
					if tc.held {
						// It waited for the writer instead of giving up at once. A
						// loaded machine can only make this longer.
						if took < compactReminderAllowance/2 {
							t.Fatalf("gave up on the writer after %v: %s", took, entry)
						}
						if _, err := writer.ExecContext(w.ctx, "ROLLBACK"); err != nil {
							t.Fatal(err)
						}
					}
					before = logged()
					if got, _ := finish(driver, hookBudget, compactReminderSteps{}, plain); got != given {
						t.Fatalf("next compact start %q; %s", got, strings.TrimPrefix(logged(), before))
					}
					if got, _ := finish(driver, hookBudget, compactReminderSteps{}, plain); got != plain.context {
						t.Fatalf("same compaction repeated %q", got)
					}
				})
			}
		}
	})
}
