//go:build darwin || linux

package cli

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/check"
	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// checkWorld is a private store and PATH. Its claude is a script: no test can
// start a real provider or use an account.
type checkWorld struct {
	*testing.T
	app      application
	bin, tmp string
	root     string
	owner    string
	anchor   int64 // where the hourly schedule of a defined job starts
	askedTerminal
}

// askedTerminal is one terminal for every command of a test.
type askedTerminal struct {
	tty     *os.File
	input   io.Writer
	display *focusTerminalOutput
	marks   int
}

func newCheckWorld(t *testing.T) *checkWorld {
	t.Helper()
	w := &checkWorld{T: t, bin: t.TempDir(), tmp: t.TempDir(), root: t.TempDir()}
	for key, value := range map[string]string{flavor.EnvHome: w.root, "HOME": t.TempDir(), "XDG_CONFIG_HOME": t.TempDir(), "TMPDIR": w.tmp,
		"TZ": "UTC", "TMUX": "", "TMUX_PANE": "", "TERM": "xterm", "PATH": "relative:" + w.bin + ":/usr/bin:/bin"} {
		t.Setenv(key, value)
	}
	w.tty, w.input, w.display = personTerminal(t)
	w.app = systemApplication()
	w.as(callerShellChain)
	w.owner = w.json(0, "identity", "create", "Worker")["identity"].(map[string]any)["id"].(string)
	// Only a recorded user may write jobs from a plain terminal.
	w.json(0, "identity", "create", "Person")
	w.json(0, "identity", "meta", "set", "user", "true", "--identity", "Person")
	w.json(0, "config", "set", "user.name", "Person", "--global")
	return w
}

func (w *checkWorld) as(chain string) {
	w.app.caller.lookup, w.app.caller.ancestry = callerKindLookup(nil), callerKindPS(chain, nil, nil)
}

func (w *checkWorld) json(status int, args ...string) map[string]any {
	w.Helper()
	var stdout, stderr bytes.Buffer
	var view map[string]any
	if code := w.app.run(w.Context(), append(args, "--json"), &stdout, &stderr); code != status || json.Unmarshal(stdout.Bytes(), &view) != nil {
		w.Fatalf("%v: exit %d, want %d\n%s%s", args, code, status, &stdout, &stderr)
	}
	return view
}

func (w *checkWorld) terminal(status int, typed string, args ...string) string {
	w.Helper()
	return w.askedTerminal.run(w.T, w.app, status, typed, args...)
}

// run runs a command as a person would, types the answer to its question,
// and returns what the terminal showed.
func (w *askedTerminal) run(t *testing.T, app application, status int, typed string, args ...string) string {
	t.Helper()
	from := len(w.display.String())
	app.stdin = w.tty
	// A question takes only an answer that is typed after it.
	ended, answered := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			shown := w.display.String()[from:]
			if strings.HasSuffix(shown, " and press Enter: ") || strings.HasSuffix(shown, " [y/N] ") {
				break
			}
			select {
			case <-ended:
				answered <- nil
				return
			case <-time.After(5 * time.Millisecond):
			}
		}
		_, err := io.WriteString(w.input, typed)
		answered <- err
	}()
	code := app.run(t.Context(), args, w.tty, w.tty)
	close(ended)
	if err := <-answered; err != nil {
		t.Fatal(err)
	}
	// A marker behind the output shows that all of it has arrived.
	w.marks++
	mark := fmt.Sprintf("[end %d]", w.marks)
	if _, err := io.WriteString(w.tty, mark); err != nil {
		t.Fatal(err)
	}
	var shown string
	waitForPrivateFake(t, t.Context(), func() (done bool, err error) {
		shown, _, done = strings.Cut(w.display.String()[from:], mark)
		return done, nil
	})
	if code != status {
		t.Fatalf("%v: exit %d, want %d\n%s", args, code, status, shown)
	}
	return shown
}

func (w *checkWorld) define(verb []string, check map[string]any) map[string]any {
	w.Helper()
	return w.tryDefine(0, verb, check)
}

func (w *checkWorld) tryDefine(status int, verb []string, check map[string]any) map[string]any {
	w.Helper()
	data, err := json.Marshal(map[string]any{"kind": "check", "ownerIdentityId": w.owner, "title": "Idle check", "message": "Report idle seats.", "check": check,
		"schedule": map[string]any{"kind": "every", "zone": "UTC", "seconds": 3600, "anchorMs": w.anchor}})
	if err != nil {
		w.Fatal(err)
	}
	file := filepath.Join(w.T.TempDir(), "job.json")
	if err := os.WriteFile(file, data, 0600); err != nil {
		w.Fatal(err)
	}
	return w.json(status, append(append([]string{"orch", "job"}, verb...), "--file", file, "--yes")...)
}

func (w *checkWorld) requests() (n int) {
	w.Helper()
	db, err := sql.Open("sqlite", filepath.Join(w.root, home.DatabaseName))
	if err != nil {
		w.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRowContext(w.Context(), "SELECT COUNT(*) FROM request_attempts").Scan(&n); err != nil {
		w.Fatal(err)
	}
	return n
}

func contains(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Errorf("missing %q in:\n%s", want, text)
		}
	}
}

func TestOnlyAPersonInATerminalApprovesACheck(t *testing.T) {
	w := newCheckWorld(t)
	probe := func(code string) map[string]any {
		return map[string]any{"probe": map[string]any{"lang": "sh", "code": code, "timeoutMs": 5000}}
	}
	w.define([]string{"add"}, probe("# a\u202eb\necho 'seat a is idle'; exit 10"))
	refused := func(view map[string]any) {
		t.Helper()
		if view["error"].(map[string]any)["code"] != "HUMAN_REQUIRED" {
			t.Fatalf("not refused: %v", view)
		}
	}
	refused(w.json(5, "orch", "job", "approve", "j1"))
	refused(w.json(5, "orch", "job", "budget", "--daily-usd", "1"))
	w.as(callerProviderChain)
	contains(t, w.terminal(5, "", "orch", "job", "approve", "j1"), "Only the user can do this")
	contains(t, w.terminal(5, "", "orch", "job", "revoke", "j1"), "Only the user can do this")
	w.as(callerShellChain)

	unapproved := w.json(1, "orch", "job", "send", "j1", "--yes")
	if code := unapproved["result"].(map[string]any)["error"].(map[string]any)["code"]; code != "unapproved" {
		t.Fatalf("unapproved run = %v", unapproved)
	}
	contains(t, w.terminal(0, "y\n", "orch", "job", "approve", "j1"), "Not approved")
	w.json(1, "orch", "job", "send", "j1", "--yes")

	shown := w.terminal(0, "j1\n", "orch", "job", "approve", "j1")
	contains(t, shown, `| # a\u{202e}b`, "| echo 'seat a is idle'; exit 10", "is not sandboxed", "PATH for the programs above: "+w.bin+":/usr/bin:/bin",
		"1 relative PATH entries are left out", "does not cover the content of any program", "Approved")
	before := w.requests()
	sent := w.json(0, "orch", "job", "send", "j1", "--yes")
	if sent["result"].(map[string]any)["status"] != "alert" || sent["requestId"] == nil || w.requests() != before+1 {
		t.Fatalf("approved run = %v", sent)
	}
	// An approval does not widen who may run the job, and a check has no
	// operation to recover.
	w.json(0, "identity", "create", "Other")
	before = w.requests()
	for _, refusal := range []struct{ code, flag, value string }{
		{"ORCH_JOB_NOT_PERMITTED", "--identity", "Other"},
		{"USAGE_ERROR", "--operation-id", "11111111-1111-4111-8111-111111111111"},
	} {
		view := w.json(1, "orch", "job", "send", "j1", "--yes", refusal.flag, refusal.value)
		if got := view["error"].(map[string]any)["code"]; got != refusal.code {
			t.Errorf("%s: %v", refusal.flag, view)
		}
	}
	if w.requests() != before {
		t.Error("a refused run told the owner")
	}
	if own := w.json(0, "orch", "job", "send", "j1", "--yes", "--identity", "Worker"); own["result"].(map[string]any)["status"] != "alert" {
		t.Errorf("the owner's own run = %v", own)
	}

	w.define([]string{"edit", "j1"}, probe("echo ok"))
	w.json(1, "orch", "job", "send", "j1", "--yes") // the edit needs a new approval
	w.terminal(0, "j1\n", "orch", "job", "approve", "j1")
	w.json(0, "orch", "job", "send", "j1", "--yes") // tells the owner that the error is over
	before = w.requests()
	if quiet := w.json(0, "orch", "job", "send", "j1", "--yes"); quiet["result"].(map[string]any)["status"] != "ok" || quiet["requestId"] != nil || w.requests() != before {
		t.Fatalf("a quiet run sent something: %v", quiet)
	}
	contains(t, w.terminal(0, "", "orch", "job", "revoke", "j1"), "Approval removed")
	w.json(1, "orch", "job", "send", "j1", "--yes")
	if left, err := os.ReadDir(w.tmp); err != nil || len(left) != 0 {
		t.Fatalf("private files were left: %v, %v", left, err)
	}
}

// Others can write in the shared temporary folder, so a run keeps nothing there.
func TestARunWorksOnlyInItsPrivateFolder(t *testing.T) {
	w := newCheckWorld(t)
	look := `{ pwd; ls -ld .; find "` + w.tmp + `"; } >> "` + w.root + `/seen"` + "\n"
	judge := w.install("judge", look+w.answers("", ""))
	w.terminal(0, "judge\n", "evaluator", "add", "judge", "--", judge)
	w.define([]string{"add"}, map[string]any{"probe": map[string]any{"lang": "sh", "code": look + "echo found; exit 10", "timeoutMs": 5000},
		"evaluator": map[string]any{"name": "judge", "timeoutMs": 5000}})
	w.terminal(0, "j1\n", "orch", "job", "approve", "j1")
	w.terminal(0, "", "orch", "job", "budget", "--daily-runs", "1", "--daily-usd", "unlimited")
	if ran := w.json(0, "orch", "job", "send", "j1", "--yes"); ran["result"].(map[string]any)["summary"] != "all busy" {
		t.Fatalf("run = %v", ran)
	}
	body, err := os.ReadFile(filepath.Join(w.root, "seen"))
	lines := strings.Split(strings.TrimSpace(string(body)), "\n")
	if err != nil || len(lines) != 6 || lines[0] == lines[3] {
		t.Fatalf("seen = %q, %v", lines, err)
	}
	state, err := filepath.EvalSymlinks(os.Getenv("XDG_STATE_HOME"))
	if err != nil {
		t.Fatal(err)
	}
	for _, at := range []int{0, 3} {
		if !strings.HasPrefix(lines[at], filepath.Join(state, "tmt/clock")+"/") || !strings.HasPrefix(lines[at+1], "drwx------") || lines[at+2] != w.tmp {
			t.Errorf("a run saw %q", lines[at:at+3])
		}
		if _, err := os.Stat(lines[at]); !os.IsNotExist(err) {
			t.Errorf("%s was left: %v", lines[at], err)
		}
	}
}

// The clock may stop while a check ends: its alert must still reach the owner.
func TestAFinishedAlertSurvivesAStoppingClock(t *testing.T) {
	w := newCheckWorld(t)
	job := w.define([]string{"add"}, map[string]any{"probe": map[string]any{"lang": "sh", "code": "echo found; exit 10", "timeoutMs": 5000}})["job"].(map[string]any)
	w.terminal(0, "j1\n", "orch", "job", "approve", "j1")
	root := home.Root{Dir: w.root, Database: home.DatabaseIn(w.root), Config: filepath.Join(w.root, "config.json")}
	store, err := storage.Open(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx, cancel := context.WithCancel(t.Context())
	runs := w.app.checkRuns(root, store)
	programs := runs.programs
	runs.programs = func(runID uint64) ports.Process {
		return extensionTestRunner(func(ctx context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
			defer cancel()
			return programs(runID).Run(ctx, spec)
		})
	}
	before := w.requests()
	_, settled, err := runs.execute(ctx, core.CheckClaimInput{JobID: job["id"].(string), Revision: uint64(job["revision"].(float64)), SlotMs: wallClock{}.NowMs(), Manual: true})
	if err != nil || settled == nil || settled.Result.Status != core.CheckAlert || w.requests() != before+1 {
		t.Fatalf("settled = %+v, %v", settled, err)
	}
}

type laterClock struct{ byMs int64 }

func (c laterClock) NowMs() int64 { return wallClock{}.NowMs() + c.byMs }

// A killed clock cannot end the program of its check. Only while that program
// works does the next clock pause the job.
func TestAKilledClockLeavesNoSecondCheckProgram(t *testing.T) {
	for name, works := range map[string]bool{"the program still works": true, "the program ended": false} {
		t.Run(name, func(t *testing.T) {
			w := newCheckWorld(t)
			job := w.define([]string{"add"}, map[string]any{"probe": map[string]any{"lang": "sh", "code": "exec sleep 60", "timeoutMs": 30000}})["job"].(map[string]any)
			w.terminal(0, "j1\n", "orch", "job", "approve", "j1")
			root := home.Root{Dir: w.root, Database: home.DatabaseIn(w.root), Config: filepath.Join(w.root, "config.json")}
			store, err := storage.Open(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			// The run that the killed clock would have settled itself never is.
			runs := w.app.checkRuns(root, store)
			claim, err := runs.service.ClaimCheck(t.Context(), core.CheckClaimInput{JobID: job["id"].(string), Revision: uint64(job["revision"].(float64)),
				SlotMs: wallClock{}.NowMs(), Manual: true, RetentionDays: 1})
			if err != nil || claim.Outcome != core.CheckClaimed {
				t.Fatalf("claim = %+v, %v", claim, err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			recorded := 0
			ended := make(chan struct{})
			runner := runs.runner
			runner.Process = runs.programs(claim.RunID)
			go func() {
				defer close(ended)
				runner.Run(ctx, check.Check{Definition: claim.Check, Path: claim.ProbePath})
			}()
			defer func() {
				cancel()
				<-ended
				if recorded > 0 && !process.GroupGone(recorded) {
					t.Errorf("group %d survived test cleanup", recorded)
				}
			}()
			db, err := sql.Open("sqlite", root.Database)
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			waitForPrivateFake(t, t.Context(), func() (bool, error) {
				err := db.QueryRowContext(t.Context(), "SELECT COALESCE(process_group,0) FROM orchestration_job_runs WHERE id=?", claim.RunID).Scan(&recorded)
				return recorded > 0, err
			})
			if !works {
				cancel()
				<-ended
			}
			runs.service = storage.NewRequestService(store, laterClock{core.CheckRunLimitMs + 1000})
			if err := runs.Interrupt(t.Context()); err != nil {
				t.Fatal(err)
			}
			var code string
			var paused bool
			if err := db.QueryRowContext(t.Context(), "SELECT error_code,(SELECT pause_by IS NOT NULL FROM orchestration_jobs WHERE id=job_id) FROM orchestration_job_runs WHERE id=?",
				claim.RunID).Scan(&code, &paused); err != nil {
				t.Fatal(err)
			}
			want := core.CheckInterrupted
			if works {
				want = core.CheckCleanupUnconfirmed
			}
			if code != string(want) || paused != works {
				t.Fatalf("settled as %s, paused %t; want %s", code, paused, want)
			}
		})
	}
}

// answers is one evaluator run: it leaves a mark and gives an ok result.
func (w *checkWorld) answers(before, after string) string {
	return `echo run >> "` + w.root + `/runs"
cat >/dev/null
echo '` + before + `{"status":"ok","summary":"all busy","items":[],"fields":{}}` + after + "'\n"
}

func (w *checkWorld) install(name, script string) string {
	w.Helper()
	path := filepath.Join(w.bin, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0700); err != nil {
		w.Fatal(err)
	}
	return path
}

func (w *checkWorld) installClaude() {
	w.install("claude", `case "$1" in
--version) echo '9.0.0 (Claude Code)'; exit;;
auth) echo '{"loggedIn":true,"authMethod":"claude.ai"}'; exit;;
esac
`+w.answers(`{"is_error":false,"subtype":"success","total_cost_usd":0.0004,"modelUsage":{"m":{"inputTokens":2,"outputTokens":5}},"structured_output":`, "}"))
}

func (w *checkWorld) wantError(code string, view map[string]any) {
	w.Helper()
	if result, ran := view["result"].(map[string]any); ran {
		view = result
	}
	if failure, _ := view["error"].(map[string]any); failure["code"] != code {
		w.Fatalf("got %v, want error %s", view, code)
	}
}

func TestAnEvaluatorNeedsRoomInEveryDailyLimit(t *testing.T) {
	w := newCheckWorld(t)
	w.installClaude()
	w.define([]string{"add"}, map[string]any{"evaluator": map[string]any{
		"name": "claude", "model": "claude-haiku-5-5", "effort": "low", "maxBudgetUsd": 0.01, "timeoutMs": 5000}})
	contains(t, w.terminal(0, "j1\n", "orch", "job", "approve", "j1"), "Evaluator: claude", "model: claude-haiku-5-5", "at most $0.01", "budget --daily-runs N --daily-usd X")
	send := []string{"orch", "job", "send", "j1", "--yes"}
	w.wantError("daily_cap", w.json(1, send...))
	contains(t, w.terminal(1, "", "orch", "job", "budget", "--daily-usd", "0.0000001"), "at most 6 decimals")
	contains(t, w.terminal(0, "", "orch", "job", "budget", "--daily-runs", "1"), "Daily limits saved", "0 of 1 used today")
	w.wantError("daily_cap", w.json(1, send...)) // its cost needs room too
	if _, err := os.Stat(filepath.Join(w.root, "runs")); !os.IsNotExist(err) {
		t.Fatalf("the evaluator started without room: %v", err)
	}
	contains(t, w.terminal(0, "", "orch", "job", "budget", "--daily-usd", "0.5"), "of $0.5 spent")
	if ran := w.json(0, send...); ran["result"].(map[string]any)["summary"] != "all busy" {
		t.Fatalf("run = %v", ran)
	}
	w.wantError("daily_cap", w.json(1, send...))
	budget := func(runs, dollars any, used float64) {
		t.Helper()
		if view := w.json(0, "orch", "job", "budget"); view["dailyUsd"] != dollars || view["dailyRuns"] != runs || view["runsToday"] != used {
			t.Fatalf("budget = %v", view)
		}
	}
	budget(1.0, 0.5, 1)
	// Each limit is lifted on its own, by the same person, and use still counts.
	w.wantError("HUMAN_REQUIRED", w.json(5, "orch", "job", "budget", "--daily-runs", "unlimited"))
	w.as(callerProviderChain)
	contains(t, w.terminal(5, "", "orch", "job", "budget", "--daily-runs", "unlimited"), "Only the user can do this")
	w.as(callerShellChain)
	budget(1.0, 0.5, 1)
	contains(t, w.terminal(1, "", "orch", "job", "budget", "--daily-runs", "Unlimited"), "or unlimited")
	contains(t, w.terminal(0, "", "orch", "job", "budget", "--daily-runs", "unlimited"), "1 used today, no daily limit", "$0.0004 of $0.5")
	w.json(0, send...)
	budget("unlimited", 0.5, 2)
	contains(t, w.terminal(0, "", "orch", "job", "budget", "--daily-usd", "unlimited"), "$0.0008 spent", "; no daily limit")
	budget("unlimited", "unlimited", 2)
	w.terminal(0, "", "orch", "job", "budget", "--daily-runs", "0")
	budget(0.0, "unlimited", 2)
	w.wantError("daily_cap", w.json(1, send...))
}

func TestAJobKeepsTheEvaluatorItWasSavedWith(t *testing.T) {
	w := newCheckWorld(t)
	w.installClaude()
	mine := w.install("judge-mine", w.answers("", ""))
	plain := map[string]any{"evaluator": map[string]any{"timeoutMs": 5000}}
	refuse := func(want string, evaluator map[string]any) {
		t.Helper()
		evaluator["timeoutMs"] = 5000
		view := w.tryDefine(1, []string{"add"}, map[string]any{"evaluator": evaluator})
		contains(t, fmt.Sprint(view), want)
	}
	refuse("there is no default. Ready now: claude", map[string]any{})
	refuse("names no evaluator. Ready now: claude", map[string]any{"name": "gone"})
	refuse("maxBudgetUsd is needed", map[string]any{"name": "claude", "model": "m-1"})
	refuse("maxBudgetUsd does not apply", map[string]any{"name": "codex", "model": "m-1", "maxBudgetUsd": 0.01})
	refuse("effort does not apply", map[string]any{"name": "agy", "model": "m-1", "effort": "low"})
	refuse("model is needed", map[string]any{"name": "codex"})

	w.terminal(0, "mine\n", "evaluator", "add", "mine", "--", mine, "--flag")
	refuse("model does not apply", map[string]any{"name": "mine", "model": "m-1"})
	w.terminal(0, "mine\n", "evaluator", "default", "mine")
	w.define([]string{"add"}, plain)
	w.terminal(0, "codex\n", "evaluator", "default", "codex", "--model", "m-1")
	saved := w.define([]string{"add"}, plain)["job"].(map[string]any)["definition"].(map[string]any)["check"].(map[string]any)["evaluator"].(map[string]any)
	if saved["name"] != "codex" || saved["model"] != "m-1" || saved["effort"] != "low" {
		t.Fatalf("second job = %v", saved)
	}

	contains(t, w.terminal(0, "j1\n", "orch", "job", "approve", "j1"), "Evaluator: mine", mine+" --flag", "does not check its sign-in", "budget --daily-runs N")
	w.terminal(0, "", "orch", "job", "budget", "--daily-runs", "9")
	send := []string{"orch", "job", "send", "j1", "--yes"}
	if ran := w.json(0, send...); ran["result"].(map[string]any)["summary"] != "all busy" {
		t.Fatalf("run = %v", ran)
	}
	contains(t, w.terminal(0, "", "evaluator", "rm", "mine"), "still used by", "j1")
	w.wantError("evaluator_missing", w.json(1, send...))
	contains(t, w.terminal(3, "", "orch", "job", "approve", "j1"), "was removed")
}

// A slot is late only while it has no record: a failed run or a missed slot is
// one, and a run by hand takes no slot.
func TestACheckIsLateUntilItsSlotHasARecord(t *testing.T) {
	slow := map[string]any{"probe": map[string]any{"lang": "sh", "code": "sleep 20", "timeoutMs": 1000}}
	capped := map[string]any{"evaluator": map[string]any{"name": "claude", "model": "claude-haiku-5-5", "effort": "low", "maxBudgetUsd": 0.01, "timeoutMs": 5000}}
	for name, tc := range map[string]struct {
		check  map[string]any
		code   string
		missed bool
	}{
		"probe timeout": {slow, "probe_timeout", false}, "daily cap": {capped, "daily_cap", false}, "missed": {capped, "daily_cap", true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newCheckWorld(t)
			w.installClaude()
			const minute = 60_000
			w.anchor = wallClock{}.NowMs() - 30*minute
			job := w.define([]string{"add"}, tc.check)["job"].(map[string]any)
			id, revision := job["id"].(string), uint64(job["revision"].(float64))
			w.terminal(0, "j1\n", "orch", "job", "approve", "j1")
			root := home.Root{Dir: w.root, Database: home.DatabaseIn(w.root), Config: filepath.Join(w.root, "config.json")}
			store, err := storage.Open(t.Context(), root)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			lane := w.app.checkRuns(root, store)
			run := func(slot int64, manual bool) {
				t.Helper()
				result, err := lane.Run(t.Context(), core.CheckClaimInput{JobID: id, Revision: revision, SlotMs: slot, Manual: manual})
				if err != nil || result == nil || result.Error == nil || string(result.Error.Code) != tc.code {
					t.Fatalf("result = %+v, %v; want %s", result, err, tc.code)
				}
			}
			late := func(want any) {
				t.Helper()
				row := w.json(0, "orch", "job", "ls")["jobs"].([]any)[0].(map[string]any)
				if row["lateAtMs"] != want {
					t.Fatalf("late = %v, want %v", row["lateAtMs"], want)
				}
			}
			late(nil) // only the clock knows where a new job starts
			run(w.anchor-60*minute, false)
			late(float64(w.anchor))
			run(wallClock{}.NowMs(), true)
			late(float64(w.anchor))
			if tc.missed {
				if err := lane.Miss(t.Context(), id, revision, w.anchor, w.anchor+minute); err != nil {
					t.Fatal(err)
				}
			} else {
				run(w.anchor, false)
			}
			late(nil)
		})
	}
}

func TestOnlyAPersonSwitchesApprovalOff(t *testing.T) {
	w := newCheckWorld(t)
	probe := func(code string) map[string]any {
		return map[string]any{"probe": map[string]any{"lang": "sh", "code": code, "timeoutMs": 5000}}
	}
	w.define([]string{"add"}, probe("echo 'ok one'"))
	w.define([]string{"add"}, probe("echo 'ok two'"))
	w.terminal(0, "j1\n", "orch", "job", "approve", "j1")
	send := func(job string) []string { return []string{"orch", "job", "send", job, "--yes"} }
	state := func(required bool, unapproved ...any) {
		t.Helper()
		view, list := w.json(0, "orch", "job", "approval"), w.json(0, "orch", "job", "ls")
		if unapproved == nil {
			unapproved = []any{}
		}
		if view["approvalRequired"] != required || (view["offSinceMs"] == nil) != required || !reflect.DeepEqual(view["unapproved"], unapproved) || list["approvalRequired"] != required {
			t.Fatalf("state = %v, list %v; want %v %v", view, list["approvalRequired"], required, unapproved)
		}
	}
	refuseBoth := func(required bool) {
		t.Helper()
		for _, to := range []string{"on", "off"} {
			w.wantError("HUMAN_REQUIRED", w.json(5, "orch", "job", "approval", to))
			w.as(callerProviderChain)
			contains(t, w.terminal(5, "", "orch", "job", "approval", to), "Only the user can do this")
			w.as(callerShellChain)
			// A marked agent session is refused with a terminal too.
			lookup := w.app.caller.lookup
			w.app.caller.lookup = func(key string) (string, bool) {
				if key == "TMT_AGENT" {
					return "1", true
				}
				return lookup(key)
			}
			contains(t, w.terminal(5, "", "orch", "job", "approval", to), "Only the user can do this")
			w.app.caller.lookup = lookup
		}
		state(required, "j2")
	}

	refuseBoth(true)
	contains(t, w.terminal(1, "", "orch", "job", "approval", "maybe"), "on or off")
	contains(t, w.terminal(0, "y\n", "orch", "job", "approval", "off"), "Nothing changed")
	contains(t, w.terminal(0, "", "orch", "job", "ls"), "not approved", "j2. They do not run until you approve")
	state(true, "j2")
	w.wantError("unapproved", w.json(1, send("j2")...))

	contains(t, w.terminal(0, "off\n", "orch", "job", "approval", "off"), "whoever wrote them", "in the background, as you and without a sandbox",
		"can run from now on: j2", "PATH for checks without an approval: "+w.bin+":/usr/bin:/bin", "off: every check runs", "j2. They run without one")
	state(false, "j2")
	refuseBoth(false)
	contains(t, w.terminal(0, "", "orch", "job", "ls"), "off: every check runs", "j2. They run without one")
	contains(t, w.terminal(0, "", "orch", "job", "show", "j2"), "Approval is off, so it runs without one")
	contains(t, w.terminal(0, "", "orch", "job", "show", "j1"), "yes. Approval is off")
	w.json(0, send("j2")...)
	w.json(0, send("j1")...)
	mark := func(job string) any {
		t.Helper()
		return w.json(0, "orch", "job", "show", job)["job"].(map[string]any)["recentRuns"].([]any)[0].(map[string]any)["check"].(map[string]any)["withoutApproval"]
	}
	if mark("j2") != true || mark("j1") != nil {
		t.Fatalf("marks = %v, %v", mark("j2"), mark("j1"))
	}
	// A changed script runs too, and loses the approval it had.
	w.define([]string{"edit", "j1"}, probe("echo 'ok changed'"))
	if ran := w.json(0, send("j1")...); ran["result"].(map[string]any)["summary"] != "ok changed" || mark("j1") != true {
		t.Fatalf("changed check = %v", ran)
	}
	w.terminal(0, "j2\n", "orch", "job", "approve", "j2")
	state(false, "j1")
	contains(t, w.terminal(0, "", "orch", "job", "revoke", "j2"), "Approval removed", "this check still runs", "job pause j2")
	w.terminal(0, "j2\n", "orch", "job", "approve", "j2")

	contains(t, w.terminal(0, "", "orch", "job", "approval", "on"), "on: a check runs only after you approve it", "j1. They do not run until you approve")
	state(true, "j1")
	w.wantError("unapproved", w.json(1, send("j1")...))
	w.json(0, send("j2")...)
}
