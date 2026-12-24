package cli

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

// The owed text is cleared before it is printed. What cannot be cleared stays
// owed, and a prompt keeps its own context either way.
func TestStartTextIsSettledBeforeItIsPrinted(t *testing.T) {
	const other = "55555555-5555-4555-8555-555555555555"
	for _, tc := range []struct {
		name                    string
		late, locked            bool
		owed, prompt, wantOwed  string
		wantIdentity, wantEmpty bool
	}{
		{name: "a start in time", owed: compactFixtureSession, wantIdentity: true},
		{name: "a start that cannot write", locked: true, owed: compactFixtureSession, wantOwed: compactFixtureSession, wantEmpty: true},
		{name: "the next prompt", late: true, owed: compactFixtureSession, prompt: "own context\n", wantIdentity: true},
		{name: "a prompt without own context", late: true, owed: compactFixtureSession, wantIdentity: true},
		{name: "a prompt that cannot write", late: true, locked: true, owed: compactFixtureSession, prompt: "own context\n", wantOwed: compactFixtureSession},
		{name: "a prompt with no room", late: true, owed: compactFixtureSession, prompt: strings.Repeat("x", 9700), wantOwed: compactFixtureSession},
		{name: "another session's text", late: true, owed: other, prompt: "own context\n"},
		{name: "nothing owed", late: true, prompt: "own context\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root, binding := compactFixture(t)
			db, err := sql.Open("sqlite", root.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.ExecContext(t.Context(), "UPDATE bindings SET start_text_owed=NULLIF(?,'')", tc.owed); err != nil {
				t.Fatal(err)
			}
			probe := core.EndpointProbe{State: core.EndpointProbeLive, Server: binding.Server, Panes: []core.PaneObservation{{ID: binding.PaneID,
				PID: binding.PanePID, Incarnation: binding.PaneIncarnation, Marker: new(binding.Marker(core.Identity{
					ID: binding.IdentityID, Name: "Direct", CanonicalName: "direct"}))}}}
			ctx, cancel := context.WithTimeout(t.Context(), hookBudget)
			defer cancel()
			ctx, budget := withHookBudget(ctx)
			run := hookRun{report: hookReport{context: tc.prompt}, workspace: &binding.Server, publication: time.Now().Add(time.Minute)}
			if tc.late {
				snapshot := core.CallerContextSnapshot{Binding: binding}
				if tc.owed != "" {
					snapshot.StartTextOwed = &tc.owed
				}
				noteOwedStartText(ctx, root, snapshot, probe, compactFixtureSession)
			} else {
				text, ok := hookStartContext(ctx, root, binding, compactFixtureSession, probe, false)
				if !ok {
					t.Fatal("no start context")
				}
				run.report = hookReport{context: text}
			}
			if tc.locked {
				release := holdCompactWriter(t, root)
				defer release()
				// The lock outlasts whatever time the callback has left.
				ctx, cancel = context.WithTimeout(ctx, 250*time.Millisecond)
				defer cancel()
			}
			app := application{caller: callerSelector{lookup: func(string) (string, bool) { return "", false }}}
			run = app.settleStartText(ctx, "claude", nil, budget, run)

			got := hookReportContext(run.report)
			if strings.Contains(got, "TMT identity:") != tc.wantIdentity || !strings.HasSuffix(got, tc.prompt) || tc.wantEmpty && got != "" {
				t.Fatalf("printed %.300q", got)
			}
			if run.failed != tc.wantEmpty {
				t.Fatalf("failed = %t", run.failed)
			}
			// Its member is admitted either way, so the next snapshot is due (#8844).
			captures := 0
			app.tmux = func() (tmux.Client, error) { captures++; return tmux.Client{}, errors.New("fixture") }
			app.captureAfterHook(t.Context(), root, run)
			if captures != 1 {
				t.Fatalf("%d snapshots after the callback", captures)
			}
			var owed string
			if err := db.QueryRowContext(t.Context(), "SELECT ifnull(start_text_owed,'') FROM bindings").Scan(&owed); err != nil || owed != tc.wantOwed {
				t.Fatalf("still owed %q (%v), want %q", owed, err, tc.wantOwed)
			}
		})
	}
}
