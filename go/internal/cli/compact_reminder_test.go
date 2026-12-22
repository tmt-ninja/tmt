package cli

import (
	"context"
	json "encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/output"
)

type fakeCompactStore struct {
	write func() error
	owed  *[]bool
}

func (s fakeCompactStore) DigestCompaction(_ context.Context, _ core.Binding, _ core.DriverName, _ string, _ int, owed bool, _ uint64) (string, error) {
	*s.owed = append(*s.owed, owed)
	if err := s.write(); err != nil {
		return "", err
	}
	return "Reminder: line\n", nil
}

func (fakeCompactStore) Close() error { return nil }

func readCompactReminderNote(t *testing.T, root home.Root, identity core.IdentityID) compactReminderNote {
	t.Helper()
	var note compactReminderNote
	body, err := os.ReadFile(filepath.Join(root.Dir, compactReminderDir, string(identity)+".json"))
	if err != nil || json.Unmarshal(body, &note) != nil {
		t.Fatalf("note %q: %v", body, err)
	}
	return note
}

// Each step that can run out of time leaves the reminder owed with its reason,
// and the next compact start of the session gives it once. Expiry is the
// cancellation of the hook's own context, never elapsed time.
func TestCompactReminderStaysOwed(t *testing.T) {
	const identity, session = core.IdentityID("reader"), "11111111-1111-4111-8111-111111111111"
	for _, provider := range []core.DriverName{core.DriverClaude, core.DriverCodex} {
		for _, tc := range []struct {
			name, step string
			near       bool // the hook deadline is inside the commit reserve
			fail       string
		}{
			{name: "budget", step: "budget", near: true},
			{name: "transcript", step: "transcript", fail: "transcript"},
			{name: "store open", step: "store-open", fail: "open"},
			{name: "store write", step: "store-write", fail: "write"},
			{name: "discarded result", step: "publish", fail: "publish"},
		} {
			t.Run(string(provider)+" "+tc.name, func(t *testing.T) {
				root := home.Root{Dir: t.TempDir()}
				var owed []bool
				attempt := func(fail string, near bool, session string) string {
					limit := time.Hour
					if near {
						limit = hookCommitReserve / 2
					}
					ctx, cancel := context.WithTimeout(t.Context(), limit)
					defer cancel()
					ctx, state := withHookBudget(ctx)
					state.provider, state.payload = provider, []byte(`{"transcript_path":"/t"}`)
					state.compaction = compactReminderSteps{
						boundary: func(context.Context, home.Root, string, string) uint64 {
							if fail == "transcript" {
								cancel()
							}
							return 7
						},
						open: func(context.Context, home.Root) (compactReminderStore, error) {
							if fail == "open" {
								return nil, errors.New("cannot open")
							}
							return fakeCompactStore{owed: &owed, write: func() error {
								if fail == "write" {
									return context.DeadlineExceeded
								}
								return nil
							}}, nil
						},
					}
					text := compactReminders(ctx, root, core.Binding{IdentityID: identity, Session: core.BindingSessionState{ProviderSessionID: &session}}, true, 4096)
					if state.reminder == nil {
						t.Fatal("compact start not noted")
					}
					report := output.Report(hookReport{context: text})
					if fail == "publish" {
						report = codexHookReport{}
					}
					state.reminder.settle(hookReportContext(report) != "")
					return hookReportContext(report)
				}
				if got := attempt(tc.fail, tc.near, session); got != "" {
					t.Fatalf("omission returned %q", got)
				}
				note := readCompactReminderNote(t, root, identity)
				if !note.Owed || note.Session != session || !strings.HasPrefix(note.Failure, tc.step+": ") || note.FailedAtMs == 0 {
					t.Fatalf("note %+v", note)
				}
				owed = nil
				// A second failure keeps the debt; success then pays it.
				attempt("open", false, session)
				if got := attempt("", false, session); got == "" || len(owed) != 1 || !owed[0] {
					t.Fatalf("owed start %q %v", got, owed)
				}
				note = readCompactReminderNote(t, root, identity)
				if note.Owed || note.Event != "boundary:7" || !strings.HasPrefix(note.Failure, "store-open: ") {
					t.Fatalf("paid note %+v", note)
				}
				attempt("", false, session)
				if len(owed) != 2 || owed[1] {
					t.Fatalf("paid debt repeated %v", owed)
				}
				attempt("write", false, session)
				owed = nil
				attempt("", false, "22222222-2222-4222-8222-222222222222")
				if len(owed) != 1 || owed[0] {
					t.Fatalf("debt crossed sessions %v", owed)
				}
			})
		}
	}
}
