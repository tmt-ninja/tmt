//go:build darwin || linux

package cli

import (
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

	"modernc.org/sqlite"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

const slowStartHookEnv = "TMT_TEST_SLOW_START_HOOK"

// hookOpensEnv names a file that gets the process id of a provider hook each
// time that hook opens the store for its event (storage.OpenExistingCapture).
// The workspace snapshot that follows its answer opens it without a log limit.
const hookOpensEnv = "TMT_TEST_HOOK_OPENS"

func recordHookOpens(path string) {
	sqlite.RegisterConnectionHook(func(_ sqlite.ExecQuerierContext, dsn string) error {
		if !strings.Contains(dsn, "/"+home.DatabaseName+"?") || !strings.Contains(dsn, "mode=rw&") ||
			!strings.Contains(dsn, "journal_size_limit") {
			return nil
		}
		file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(file, os.Getpid())
		return errors.Join(err, file.Close())
	})
}

// slowStartStore takes the callback's time away right after a commit. The file
// slow has one line for each commit until then, from the one that admits the
// member's session on.
type slowStartStore struct {
	*storage.Storage
	gate string
}

func (s slowStartStore) Write(ctx context.Context, fn func(ports.StoreTx) error) error {
	err := s.Storage.Write(ctx, fn)
	if err != nil {
		return err
	}
	var admitted bool
	if err := s.Read(ctx, func(tx ports.StoreTx) error {
		identity, err := tx.Identities().FindByCanonicalName("worker")
		if err != nil || identity == nil {
			return err
		}
		binding, err := tx.Bindings().FindByIdentity(identity.ID)
		admitted = binding != nil && binding.Session.ProviderSessionID != nil
		return err
	}); err != nil || !admitted {
		return err
	}
	path := filepath.Join(s.gate, "slow")
	left, err := os.ReadFile(path)
	switch {
	case err != nil:
		return nil
	case len(left) > 1:
		return os.WriteFile(path, left[1:], 0o600)
	}
	time.Sleep(hookBudget)
	return os.Remove(path)
}

// notBeforeTheTest starts a callback's time so much later that a slow computer
// does not use it up: the store refuses a writer's wait of more than 30 seconds.
const notBeforeTheTest = 30*time.Second - hookBudget

// runSlowStartHookCLI makes this test binary the CLI. Only a provider hook
// differs: each file named slow in the gate directory ends the time of one, and
// the others have time enough on a slow computer.
func runSlowStartHookCLI(gate string, args []string) int {
	if len(args) > 0 && args[0] == "__digest-hook" {
		// The race detector holds each process for a second at its exit. A digest
		// hook waits 1.4 seconds for its worker to end, so the worker, which
		// inherits this, ends when its work does. The last value of an option counts.
		_ = os.Setenv("GORACE", os.Getenv("GORACE")+" atexit_sleep_ms=0")
	}
	if path := os.Getenv(hookOpensEnv); path != "" && len(args) > 0 && args[0] == "__hook" {
		recordHookOpens(path)
	}
	if gate == "" || len(args) == 0 || args[0] != "__hook" {
		return ProcessMain(args, os.Stdout, os.Stderr)
	}
	ctx := context.Background()
	invoke.RetainForCallOnly()
	app := systemApplication()
	app.processEntry = true
	if executable, err := os.Executable(); err == nil {
		invoke.DeclareCore(install.CallbackExecutable(executable))
		app.hookFlusherExecutable = executable
	}
	if _, err := os.Stat(filepath.Join(gate, "slow")); err != nil {
		app.hookStarted = time.Now().Add(notBeforeTheTest)
		return app.run(ctx, args, os.Stdout, os.Stderr)
	}
	dir := os.Getenv(flavor.EnvHome)
	store, err := storage.Open(ctx, home.Root{Dir: dir, Database: filepath.Join(dir, home.DatabaseName)})
	if err != nil {
		return 1
	}
	defer store.Close()
	app.store = slowStartStore{store, gate}
	return app.run(ctx, args, os.Stdout, os.Stderr)
}

// slowStartTools installs this test binary as the CLI, next to fake agents. It
// is a file of its own: Linux resolves a symbolic link to the test's own name,
// which Claude's launch does not accept as a callback.
func slowStartTools(t *testing.T, agents ...string) (tmt, bin string) {
	t.Helper()
	bin = t.TempDir()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	tmt = filepath.Join(bin, flavor.Binary)
	if os.Link(self, tmt) != nil {
		body, err := os.ReadFile(self)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(tmt, body, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for _, agent := range agents {
		buildPrivateFixture(t, t.Context(), filepath.Join(bin, agent), "../../test/fixtures/fakeagent")
	}
	tmuxtest.TraceWrapper(t, bin)
	return tmt, bin
}

// #8912: a start whose time ended between the admission and its answer left
// the member without its identity text, and nothing sent it later.
func TestALateStartTextComesWithTheNextPromptOnce(t *testing.T) {
	tmt, bin := slowStartTools(t, "claude", "codex", "agy", "pi")
	for _, tc := range []struct{ tool, name, slow, want string }{
		{"claude", "in time", "", "SessionStart first"},
		{"claude", "late", "\n", "UserPromptSubmit first"},
		{"codex", "in time", "", "SessionStart first"},
		{"codex", "late", "\n", "UserPromptSubmit first"},
		// Agy starts its session with its first prompt and commits that after the start.
		{"agy", "in time", "", "PreInvocation first"},
		{"agy", "late after its start", "\n", "PreInvocation second"},
		{"agy", "late after its first prompt", "\n\n", "PreInvocation second"},
		{"pi", "in time", "", "session_start first"},
		{"pi", "late", "\n", "before_agent_start first"},
	} {
		t.Run(tc.tool+" "+tc.name, func(t *testing.T) {
			t.Parallel()
			w := newRestartWorld(t, tmt, bin)
			w.mode(tc.tool+"-contexts", true)
			gate := t.TempDir()
			w.server.Run("set-environment", "-g", slowStartHookEnv, gate)
			w.env = append(w.env, slowStartHookEnv+"="+gate)
			if tc.slow != "" {
				if err := os.WriteFile(filepath.Join(gate, "slow"), []byte(tc.slow), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			pane := w.terminal()
			w.say(pane, w.tmt+" run --save worker "+tc.tool)
			w.until("the agent started", func() bool { return len(w.starts()) == 1 })
			db, err := sql.Open("sqlite", "file:"+filepath.Join(w.dir, "state", home.DatabaseName)+"?mode=ro&_pragma=busy_timeout(5000)")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			row := func() (owed, reason string) {
				t.Helper()
				if err := db.QueryRowContext(t.Context(), `SELECT ifnull(b.start_text_owed,''),ifnull(l.step||' '||l.reason,'')
					FROM bindings b JOIN launch_observations l ON l.binding_id=b.id`).Scan(&owed, &reason); err != nil {
					t.Fatal(err)
				}
				return owed, reason
			}
			// The second turn lasts until the launch was looked at in it.
			w.mode(tc.tool+"-work", true)
			for i, text := range []string{"first", "work", "third"} {
				w.say(pane, text)
				if tc.slow != "" && strings.HasSuffix(tc.want, []string{"first", "second", "third"}[i]) {
					// The slow hook had no time left to say why. The late text
					// does, until an Agy turn ends cleanly.
					w.until("the reason is recorded", func() bool { _, reason := row(); return reason == "context budget_timeout" })
				}
				if text == "work" {
					w.mode(tc.tool+"-work", false)
				}
				w.until("turn "+text+" ended", func() bool {
					stops := 0
					for _, record := range w.records() {
						if record.Kind == "stop" {
							stops++
						}
					}
					return stops == i+1
				})
			}
			if _, err := os.Stat(filepath.Join(gate, "slow")); err == nil {
				t.Fatal("no start was delayed")
			}
			w.until("worker is idle in its session", func() bool {
				member := w.member("worker")
				return member.RunningDriver == tc.tool && member.Resume.Session == w.starts()[0].Session
			})
			// The answers that carry the identity, each before the turn it belongs to.
			var got []string
			turn := 0
			for _, record := range w.records() {
				if record.Kind == "stop" {
					turn++
				}
				if strings.HasPrefix(record.Kind, "context ") && strings.Contains(record.Prompt, "TMT identity:") {
					got = append(got, strings.TrimPrefix(record.Kind, "context ")+" "+[]string{"first", "second", "third"}[turn])
				}
			}
			w.say(pane, "/quit")
			w.until("the agent ended", func() bool {
				return slices.ContainsFunc(w.records(), func(r fakeAgentRecord) bool { return r.Kind == "end" })
			})
			if owed, reason := row(); owed != "" || tc.slow == "" && reason != "" {
				t.Errorf("owes %q, reason %q", owed, reason)
			}
			if len(got) != 1 || got[0] != tc.want {
				t.Fatalf("the identity came with %q, want once with %q\n%+v", got, tc.want, w.records())
			}
		})
	}
}

// #9487: a start that came before its launch was admitted waited 500 ms for
// another writer and then gave the member's session up, though most of its time
// was left and no later event repeats it.
func TestAStartWaitsForAnotherWriter(t *testing.T) {
	tmt, bin := slowStartTools(t, "claude", "pi")
	for _, tool := range []string{"claude", "pi"} {
		t.Run(tool, func(t *testing.T) {
			t.Parallel()
			w := newRestartWorld(t, tmt, bin)
			gate := t.TempDir()
			w.server.Run("set-environment", "-g", slowStartHookEnv, gate)
			w.env = append(w.env, slowStartHookEnv+"="+gate)
			pane := w.terminal()
			conn, err := w.database().Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			exec := func(statement string) {
				t.Helper()
				if _, err := conn.ExecContext(t.Context(), statement); err != nil {
					t.Fatal(err)
				}
			}
			w.say(pane, w.tmt+" run --save worker "+tool)
			// The start options are the last thing written before the agent starts;
			// its hook and its launch's admission come after them.
			for end := time.Now().Add(40 * time.Second); ; time.Sleep(2 * time.Millisecond) {
				exec("BEGIN IMMEDIATE")
				var recorded int
				if err := conn.QueryRowContext(t.Context(), "SELECT count(*) FROM identity_start_options WHERE options IS NOT NULL").Scan(&recorded); err != nil {
					t.Fatal(err)
				}
				if recorded == 1 {
					break
				}
				exec("ROLLBACK")
				if time.Now().After(end) {
					t.Fatalf("no start options were recorded\n%s", w.screens())
				}
			}
			for end := time.Now().Add(40 * time.Second); len(w.starts()) != 1; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(end) {
					t.Fatalf("the agent did not start\n%s", w.screens())
				}
			}
			// The other writer is busy for longer than an ordinary hook write waits.
			time.Sleep(1500 * time.Millisecond)
			exec("ROLLBACK")
			var member listedMember
			defer func() {
				if t.Failed() {
					t.Logf("worker is %+v", member)
				}
			}()
			// A start before its admission may say that it has no context yet:
			// the next prompt brings the text it owes.
			w.until("the member's session is known", func() bool {
				member = w.member("worker")
				return member.RunningDriver == tool && member.Resume.Session == w.starts()[0].Session &&
					(tool == "pi" || member.Session.Activity.State == "idle")
			})
		})
	}
}

// #9688: a prompt gave up on another writer after 500 ms, though most of its
// time was left. No later event repeats it, so the whole turn was shown as
// idle, and a restart that waits for a turn did not wait.
//
// #9751: a prompt whose session is not known yet first writes that session.
// Pi tells it only at a start.
//
// #7845: an Agy prompt opened the store three times, two of them after its wait
// for the other writer. Each open checks the whole migration history, so a slow
// computer had no time left for the prompt itself.
func TestAPromptWaitsForAnotherWriter(t *testing.T) {
	tmt, bin := slowStartTools(t, "claude", "codex", "agy", "pi")
	for _, tc := range []struct {
		tool    string
		unknown bool
	}{{"claude", false}, {"codex", false}, {"agy", false}, {"pi", false}, {"claude", true}, {"codex", true}, {"agy", true}} {
		tool, name := tc.tool, tc.tool
		if tc.unknown {
			name += " of an unknown session"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newRestartWorld(t, tmt, bin)
			opens := filepath.Join(t.TempDir(), "opens")
			w.server.Run("set-environment", "-g", hookOpensEnv, opens)
			w.env = append(w.env, hookOpensEnv+"="+opens)
			pane := w.terminal()
			w.say(pane, w.tmt+" run --save worker "+tool)
			w.until("the agent started", func() bool { return len(w.starts()) == 1 })
			state := func() string { return w.member("worker").Session.Activity.State }
			w.say(pane, "first")
			// Claude and Pi are idle before their first turn too, and what is
			// typed then joins that turn. So first its end, then the state.
			w.until("the first turn ended", func() bool {
				return slices.ContainsFunc(w.records(), func(r fakeAgentRecord) bool { return r.Kind == "stop" }) && state() == "idle"
			})
			w.mode(tool+"-work", true)
			conn, err := w.database().Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if tc.unknown {
				// What a session leaves whose start was not seen.
				if _, err := conn.ExecContext(t.Context(), "UPDATE bindings SET observed_provider_session_id=NULL, runtime_state='unknown'"); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := conn.ExecContext(t.Context(), "BEGIN IMMEDIATE"); err != nil {
				t.Fatal(err)
			}
			w.say(pane, "work")
			// The other writer is busy for longer than an ordinary hook write waits.
			time.Sleep(1500 * time.Millisecond)
			if _, err := conn.ExecContext(t.Context(), "ROLLBACK"); err != nil {
				t.Fatal(err)
			}
			w.until("the member works", func() bool { return state() == "working" })
			if tool == "agy" {
				// An agent's hooks run one after another, and this turn is held: the last is the prompt's.
				data, err := os.ReadFile(opens)
				hooks := strings.Fields(string(data))
				if err != nil || len(hooks) == 0 {
					t.Fatalf("no hook opened the store: %v", err)
				}
				times := 0
				for _, hook := range hooks {
					if hook == hooks[len(hooks)-1] {
						times++
					}
				}
				if times != 1 {
					t.Errorf("the prompt's hook opened the store %d times, want once", times)
				}
			}
			w.mode(tool+"-work", false)
			w.until("its turn ended", func() bool { return state() == "idle" })
		})
	}
}
