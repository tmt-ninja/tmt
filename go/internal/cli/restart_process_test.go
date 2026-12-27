//go:build darwin || linux

package cli

import (
	"context"
	"database/sql"
	"encoding/json"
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
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/providerblock"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// restartWorld is one private tmux server and TMT root whose members run the
// self-driving fake agent through `tmt run`.
type restartWorld struct {
	t      *testing.T
	ctx    context.Context
	server *tmuxtest.Server
	tmt    string
	dir    string
	path   string
	env    []string
	root   home.Root
}

type fakeAgentRecord struct {
	Reviewer                                         string
	Kind, Name, Pane, Session, Model, Effort, Prompt string
	Resumed                                          bool
}

type listedMember struct {
	ID, Name, Pane, RunningDriver string
	Session                       struct{ Activity struct{ State string } }
	Resume                        struct{ Driver, Session, Model string }
	Operation                     *struct{ ID, Kind, State, Driver, From, Model, Effort, Reason string }
}

func newRestartWorld(t *testing.T, tmt, bin string) *restartWorld {
	t.Helper()
	return newRestartWorldIn(t, t.TempDir(), tmt, bin)
}

func newRestartWorldIn(t *testing.T, world, tmt, bin string) *restartWorld {
	t.Helper()
	return restartWorldOn(t, world, tmt, bin, tmuxtest.Start(t))
}

func restartWorldOn(t *testing.T, world, tmt, bin string, server *tmuxtest.Server) *restartWorld {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	t.Cleanup(cancel)
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	if err := os.MkdirAll(filepath.Join(world, "mode"), 0o700); err != nil {
		t.Fatal(err)
	}
	path, err := providerblock.Guard(bin + ":" + clitest.ToolPath)
	if err != nil {
		t.Fatal(err)
	}
	w := &restartWorld{t: t, ctx: ctx, server: server, tmt: tmt, dir: world, path: path, root: root,
		env: clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(), "HOME="+world, flavor.EnvHome+"="+root.Dir,
			"PATH="+path, "TMT_EXECUTABLE="+tmt, "CLAUDE_CONFIG_DIR="+filepath.Join(world, "claude"),
			"CODEX_HOME="+filepath.Join(world, "codex"), "PI_CODING_AGENT_DIR="+filepath.Join(world, "pi"), "TMT_FAKE_AGENT="+world, "TMT_HOOK_DEBUG=1"))}
	// A window that a restart opens has only the server's environment.
	for _, entry := range w.env {
		name, value, _ := strings.Cut(entry, "=")
		w.server.Run("set-environment", "-g", name, value)
	}
	t.Cleanup(func() { w.leave(root.Dir) })
	return w
}

// leave quits every agent and its shell, then waits for the last hook writes,
// so nothing writes into the world while it is removed.
func (w *restartWorld) leave(state string) {
	// No turn stays held, so every agent reads what is typed.
	if err := os.RemoveAll(filepath.Join(w.dir, "mode")); err != nil {
		w.t.Error(err)
	}
	// The agent takes one of them, its shell the other.
	words := [2]string{"/quit", "exit"}
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		left := 0
		for pane := range strings.FieldsSeq(w.server.Run("list-panes", "-a", "-F", "#{pane_id}")) {
			if pane != "%0" {
				left++
				// The word before can close the pane now; one that stays is in the next list.
				if _, err := w.server.Try("send-keys", "-t", pane, "-l", words[0]); err == nil {
					_, _ = w.server.Try("send-keys", "-t", pane, "Enter")
				}
			}
		}
		words[0], words[1] = words[1], words[0]
		if logs, err := filepath.Glob(filepath.Join(state, "hook-flush-*.log")); left == 0 && err == nil && len(logs) == 0 {
			return
		}
	}
	kept := ""
	logs, _ := filepath.Glob(filepath.Join(state, "hook-flush-*.log"))
	for _, path := range logs {
		text, _ := os.ReadFile(path)
		kept += fmt.Sprintf("%s: %q\n", filepath.Base(path), text)
	}
	w.t.Errorf("the agents did not end\nflusher logs:\n%slog %+v\n%s", kept, w.records(), w.screens())
}

func (w *restartWorld) run(status int, args ...string) string {
	w.t.Helper()
	res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.tmt, Args: args, Env: w.env, Dir: w.dir, Timeout: 20 * time.Second, MaxOut: 1 << 20})
	if err != nil || res.ExitCode != status {
		w.t.Fatalf("%q exit %d (%v), want %d: %s%s", args, res.ExitCode, err, status, res.Stdout, res.Stderr)
	}
	return string(res.Stdout)
}

// member is the listed member, or nothing while it has not bound yet.
func (w *restartWorld) member(name string) listedMember {
	w.t.Helper()
	var listed struct{ Identities []listedMember }
	if err := json.Unmarshal([]byte(w.run(0, "ls", "--json")), &listed); err != nil {
		w.t.Fatal(err)
	}
	at := slices.IndexFunc(listed.Identities, func(m listedMember) bool { return m.Name == name })
	if at < 0 {
		return listedMember{}
	}
	return listed.Identities[at]
}

func (w *restartWorld) records() (records []fakeAgentRecord) {
	raw, _ := os.ReadFile(filepath.Join(w.dir, "log.jsonl"))
	for line := range strings.Lines(string(raw)) {
		var record fakeAgentRecord
		if json.Unmarshal([]byte(line), &record) == nil {
			records = append(records, record)
		}
	}
	return records
}

// starts are the launches of the fake agents, in order.
func (w *restartWorld) starts() (starts []fakeAgentRecord) {
	for _, record := range w.records() {
		if record.Kind == "start" {
			starts = append(starts, record)
		}
	}
	return starts
}

// ended are the agents that a signal ended or that ignored one.
func (w *restartWorld) ended() (ended []fakeAgentRecord) {
	for _, record := range w.records() {
		if record.Kind == "end" || record.Kind == "ignored" {
			ended = append(ended, record)
		}
	}
	return ended
}

func (w *restartWorld) database() *sql.DB {
	w.t.Helper()
	db, err := sql.Open("sqlite", "file:"+w.root.Database+"?mode=rw&_pragma=busy_timeout(5000)")
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = db.Close() })
	return db
}

// readThenChanged changes the store right after each read of it.
type readThenChanged struct {
	ports.Store
	change func()
}

func (s readThenChanged) Read(ctx context.Context, fn func(ports.StoreTx) error) error {
	err := s.Store.Read(ctx, fn)
	s.change()
	return err
}

// beforeStop runs one change together with the write that begins the stop.
func (w *restartWorld) beforeStop(change string) {
	w.t.Helper()
	for _, event := range []string{"INSERT", "UPDATE"} {
		if _, err := w.database().ExecContext(w.ctx, `CREATE TRIGGER before_stop_`+event+` AFTER `+event+` ON identity_metadata
			WHEN NEW.key = 'member.operation' AND json_extract(NEW.value, '$.state') = 'starting' AND json_extract(NEW.value, '$.stopped') IS NULL
			BEGIN `+change+`; END`); err != nil {
			w.t.Fatal(err)
		}
	}
}

// replacedAtOnce has the store itself count, at each change of an operation,
// the members whose old agent is being stopped and whose launcher did not take
// over yet. That is what a restart's turn protects. "starting" lasts longer: the
// next member's turn begins while the new agent still comes up.
func (w *restartWorld) replacedAtOnce() (result func() (members, most int)) {
	w.t.Helper()
	database := w.database()
	const inTurn = `(json_extract(value, '$.state') = 'handoff' OR
		json_extract(value, '$.state') = 'starting' AND json_extract(value, '$.owner') IS NOT NULL)`
	statements := []string{`CREATE TABLE test_replaced (identity_id TEXT, members INTEGER)`}
	for _, event := range []string{"INSERT", "UPDATE"} {
		statements = append(statements, `CREATE TRIGGER replaced_`+event+` AFTER `+event+` ON identity_metadata WHEN NEW.key = 'member.operation'
			BEGIN INSERT INTO test_replaced SELECT NEW.identity_id, count(*) FROM identity_metadata WHERE key = 'member.operation' AND `+inTurn+`
			HAVING sum(identity_id = NEW.identity_id) > 0; END`)
	}
	for _, statement := range statements {
		if _, err := database.ExecContext(w.ctx, statement); err != nil {
			w.t.Fatal(err)
		}
	}
	return func() (members, most int) {
		w.t.Helper()
		if err := database.QueryRowContext(w.ctx, `SELECT count(DISTINCT identity_id), COALESCE(max(members), 0) FROM test_replaced`).Scan(&members, &most); err != nil {
			w.t.Fatal(err)
		}
		return members, most
	}
}

func (w *restartWorld) screens() string {
	var screens strings.Builder
	// A hook that spent its budget recorded nothing, and says so only here.
	hooks, _ := os.ReadFile(filepath.Join(w.dir, "hooks.log"))
	screens.Write(hooks)
	for line := range strings.Lines(w.server.Run("list-panes", "-a", "-F", "#{pane_id} #{pane_current_command}")) {
		pane, _, _ := strings.Cut(line, " ")
		screens.WriteString(line + strings.TrimSpace(w.server.Run("capture-pane", "-p", "-J", "-t", pane)) + "\n")
	}
	return screens.String()
}

// until waits for one step, and shows every pane when it does not come.
func (w *restartWorld) until(what string, ready func() bool) {
	w.t.Helper()
	for end := time.Now().Add(40 * time.Second); !ready(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(end) || w.ctx.Err() != nil {
			w.t.Fatalf("not %s in time\nlog %+v\n%s", what, w.records(), w.screens())
		}
	}
}

// atSignIn waits for the member's agent to ask for its sign-in. It logs its
// start before it looks whether it has to.
func (w *restartWorld) atSignIn(name, pane string, starts int) {
	w.t.Helper()
	w.until(name+" at the sign-in", func() bool {
		return len(w.starts()) == starts && strings.Contains(w.server.Run("capture-pane", "-p", "-t", pane), "Select login method:") &&
			w.member(name).Pane == pane
	})
}

func (w *restartWorld) mode(name string, on bool) {
	w.t.Helper()
	path := filepath.Join(w.dir, "mode", name)
	if on {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			w.t.Fatal(err)
		}
	} else if err := os.Remove(path); err != nil {
		w.t.Fatal(err)
	}
}

// start runs a member in a shell of its own and answers its pane once the
// agent has reported itself.
func (w *restartWorld) start(name, tool string) string {
	w.t.Helper()
	pane := w.shell()
	w.say(pane, w.tmt+" run --save --effort medium "+name+" "+tool)
	if tool == "codex" {
		// Codex reports its session in its first turn.
		w.until(name+" ready", func() bool {
			return slices.ContainsFunc(w.starts(), func(r fakeAgentRecord) bool { return r.Pane == pane })
		})
		w.say(pane, "hello")
	}
	w.until(name+" idle", func() bool {
		member := w.member(name)
		return member.RunningDriver == tool && member.Session.Activity.State == "idle"
	})
	return pane
}

func (w *restartWorld) say(pane, text string) {
	w.server.Run("send-keys", "-t", pane, "-l", text)
	w.server.Run("send-keys", "-t", pane, "Enter")
}

// afresh types a command onto an empty screen, so that nothing from before is
// taken for its answer. The shell's own clear comes only when it gets to run.
func (w *restartWorld) afresh(pane, command string) {
	w.server.Run("send-keys", "-R", "-t", pane)
	w.say(pane, "clear; "+command)
}

// settled waits for the member's operation to reach one of the states.
func (w *restartWorld) settled(name string, states ...string) listedMember {
	w.t.Helper()
	var member listedMember
	w.until(name+" "+strings.Join(states, " or "), func() bool {
		member = w.member(name)
		return member.Operation != nil && slices.Contains(states, member.Operation.State)
	})
	return member
}

func (w *restartWorld) restart(name string, options ...string) listedMember {
	w.t.Helper()
	w.run(0, append(append([]string{"restart"}, options...), "--", name)...)
	return w.settled(name, "done", "failed")
}

// A driver that exits at launch can fail before the command returns or
// afterwards. In either case the caller checks the final operation too.
func (w *restartWorld) requestFailedLaunch(name, driver string, options ...string) {
	w.t.Helper()
	args := append(append([]string{"restart"}, options...), "--", name)
	res, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: w.tmt, Args: args, Env: w.env, Dir: w.dir, Timeout: 20 * time.Second, MaxOut: 1 << 20})
	requested := res.ExitCode == 0 && strings.Contains(string(res.Stdout), "Restart requested for "+name+"; follow it with: "+flavor.Binary+" ls -- "+name)
	failed := res.ExitCode == 1 && strings.Contains(string(res.Stderr), "Restart of "+name+" failed. "+driver+" ended before it was ready")
	if err != nil || !requested && !failed || strings.Contains(string(res.Stdout)+string(res.Stderr), "✓") {
		w.t.Fatalf("%q exit %d (%v): %s%s", args, res.ExitCode, err, res.Stdout, res.Stderr)
	}
}

// forget removes a conversation of Claude from the world's own folder.
func (w *restartWorld) forget(session string) {
	w.t.Helper()
	if err := os.Remove(filepath.Join(w.dir, "claude", "projects", "fake", session+".jsonl")); err != nil {
		w.t.Fatal(err)
	}
}

// turn has the member take one message and end its turn.
func (w *restartWorld) turn(name, pane string) {
	w.t.Helper()
	w.say(pane, "hello")
	w.until(name+" to end a turn", func() bool {
		return slices.ContainsFunc(w.records(), func(r fakeAgentRecord) bool { return r.Pane == pane && r.Kind == "stop" }) &&
			w.member(name).Session.Activity.State == "idle"
	})
}

func TestRestartKeepsAMemberInItsPlace(t *testing.T) {
	bin := t.TempDir()
	tmt := filepath.Join(bin, flavor.Binary)
	buildPrivateFixture(t, t.Context(), tmt, "../../cmd/tmt")
	for _, name := range []string{"claude", "codex"} {
		buildPrivateFixture(t, t.Context(), filepath.Join(bin, name), "../../test/fixtures/fakeagent")
	}
	tmuxtest.TraceWrapper(t, bin)
	run := func(name string, body func(*testing.T, *restartWorld)) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			body(t, newRestartWorld(t, tmt, bin))
		})
	}
	// check reads back what runs, where, and what Core recorded.
	check := func(t *testing.T, w *restartWorld, member listedMember, pane string, want fakeAgentRecord) {
		t.Helper()
		starts := w.starts()
		last := starts[len(starts)-1]
		want.Kind, want.Pane, last.Prompt = "start", pane, ""
		if member.Operation.State != "done" || member.Pane != pane || last != want ||
			member.RunningDriver != want.Name || member.Resume.Driver != want.Name || member.Resume.Session != want.Session {
			t.Fatalf("member %+v operation %+v\nstarted %+v\nwant    %+v", member, member.Operation, last, want)
		}
		if panes := strings.Fields(w.server.Run("list-panes", "-a", "-F", "#{pane_id}")); len(panes) != 2 {
			t.Fatalf("panes %q", panes)
		}
	}

	run("the same conversation keeps changed settings", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		session := w.starts()[0].Session
		want := fakeAgentRecord{Name: "claude", Session: session, Resumed: true, Model: "claude-opus-5-6", Effort: "medium"}
		check(t, w, w.restart("worker"), pane, want)
		want.Effort = "high"
		check(t, w, w.restart("worker", "--effort", "high"), pane, want)
		want.Model = "claude-sonnet-5-6"
		check(t, w, w.restart("worker", "--model", "claude-sonnet-5-6"), pane, want)
		check(t, w, w.restart("worker"), pane, want)
		member := w.restart("worker", "--new")
		want.Resumed, want.Session = false, member.Resume.Session
		check(t, w, member, pane, want)
		if starts := w.starts(); member.Resume.Session == session || !strings.Contains(starts[len(starts)-1].Prompt, "Continue identity worker") {
			t.Fatalf("a new conversation starts from the notes: %+v", starts[len(starts)-1])
		}
	})
	run("each tool gets its own conversation back", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		claude := fakeAgentRecord{Name: "claude", Session: w.starts()[0].Session, Resumed: true, Model: "claude-opus-5-6", Effort: "medium"}
		member := w.restart("worker", "--driver", "codex", "--effort", "high")
		codex := fakeAgentRecord{Name: "codex", Session: member.Resume.Session, Model: "gpt-6.3-astra", Effort: "high"}
		check(t, w, member, pane, codex)
		check(t, w, w.restart("worker", "--driver", "claude"), pane, claude)
		codex.Resumed = true
		check(t, w, w.restart("worker", "--driver", "codex"), pane, codex)
	})
	run("a working member restarts when its turn ends", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		w.mode("claude-work", true)
		w.say(pane, "work")
		w.until("working", func() bool { return w.member("worker").Session.Activity.State == "working" })
		w.run(0, "restart", "--when-idle", "--", "worker")
		if member := w.member("worker"); member.Operation == nil || member.Operation.State != "waiting" {
			t.Fatalf("operation %+v", member.Operation)
		}
		w.run(0, "restart", "--cancel", "--", "worker")
		if member := w.member("worker"); member.Operation != nil || len(w.starts()) != 1 {
			t.Fatalf("cancelled: %+v, %d starts", member.Operation, len(w.starts()))
		}
		w.run(0, "restart", "--when-idle", "--effort", "low", "--", "worker")
		w.mode("claude-work", false)
		check(t, w, w.settled("worker", "done", "failed"), pane,
			fakeAgentRecord{Name: "claude", Session: w.starts()[0].Session, Resumed: true, Model: "claude-opus-5-6", Effort: "low"})
		w.run(1, "restart", "--cancel", "--", "worker")
	})
	run("a turn end that comes just before the restart is not missed", func(t *testing.T, w *restartWorld) {
		// A turn end looks for waiting restarts before its report is stored.
		// Here it has looked already: only its report comes after the command.
		pane := w.start("worker", "claude")
		report := func(from, to string) {
			t.Helper()
			db, err := sql.Open("sqlite", "file:"+w.root.Database+"?_pragma=busy_timeout(5000)")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			result, err := db.ExecContext(t.Context(), `UPDATE identity_session_preferences SET driver_state=json_set(driver_state,'$.activity.state',?2)
				WHERE json_extract(driver_state,'$.activity.state')=?1`, from, to)
			if err != nil {
				t.Fatal(err)
			}
			if changed, _ := result.RowsAffected(); changed != 1 {
				t.Fatalf("%s to %s changed %d rows", from, to, changed)
			}
		}
		report("idle", "working")
		w.run(0, "restart", "--when-idle", "--effort", "low", "--", "worker")
		if member := w.member("worker"); member.Operation == nil || member.Operation.State != "waiting" {
			t.Fatalf("operation %+v", member.Operation)
		}
		report("working", "idle")
		check(t, w, w.settled("worker", "done", "failed"), pane,
			fakeAgentRecord{Name: "claude", Session: w.starts()[0].Session, Resumed: true, Model: "claude-opus-5-6", Effort: "low"})
	})
	run("a turn that starts in the queue ends first", func(t *testing.T, w *restartWorld) {
		w.start("one", "claude")
		pane := w.start("two", "claude")
		w.mode("claude-slow", true)
		w.run(0, "restart", "--driver", "codex", "--", "one")
		w.settled("one", "handoff")
		w.run(0, "restart", "--when-idle", "--effort", "high", "--", "two")
		w.settled("two", "queued")
		w.mode("claude-work", true)
		w.say(pane, "work")
		w.until("two working", func() bool { return w.member("two").Session.Activity.State == "working" })
		w.mode("claude-slow", false)
		w.settled("one", "done")
		// The turn on the machine is two's now, and it gives it back.
		if member := w.settled("two", "waiting", "starting", "done", "failed"); member.Operation.State != "waiting" || len(w.starts()) != 3 {
			t.Fatalf("operation %+v, starts %+v", member.Operation, w.starts())
		}
		w.run(0, "restart", "--when-idle", "--", "one")
		if member := w.settled("one", "done", "failed"); member.Operation.State != "done" || w.member("two").Operation.State != "waiting" {
			t.Fatalf("the next member did not go on: %+v", member.Operation)
		}
		w.mode("claude-work", false)
		if member := w.settled("two", "done", "failed"); member.Operation.State != "done" || member.Pane != pane {
			t.Fatalf("member %+v operation %+v", member, member.Operation)
		}
		var kinds []string
		for _, record := range w.records() {
			if record.Pane == pane && record.Name == "claude" {
				kinds = append(kinds, record.Kind)
			}
		}
		if got := strings.Join(kinds, " "); got != "start prompt stop end start" {
			t.Fatalf("two went %q", got)
		}
	})
	run("an agent that ends after the stop's limit is still replaced", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		w.mode("claude-late", true)
		check(t, w, w.restart("worker", "--effort", "high"), pane,
			fakeAgentRecord{Name: "claude", Session: w.starts()[0].Session, Resumed: true, Model: "claude-opus-5-6", Effort: "high"})
	})
	run("an agent that does not stop keeps running", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		w.mode("claude-stubborn", true)
		member := w.restart("worker", "--effort", "high")
		ignored := 0
		for _, record := range w.records() {
			if record.Kind == "ignored" {
				ignored++
			}
		}
		if member.Operation.State != "failed" || member.Operation.Reason != "worker was asked to stop, but still runs. Once it has ended, bring it back in its pane with: "+flavor.Binary+" resume --effort high -- worker" ||
			member.Pane != pane || member.RunningDriver != "claude" || len(w.starts()) != 1 || ignored != 1 {
			t.Fatalf("member %+v operation %+v, %d TERM, starts %+v", member, member.Operation, ignored, w.starts())
		}
	})
	// A hook of the turn that just ended writes the member's record between the
	// worker's read and its stop: "starting" is written exactly there.
	run("a record that changes before the stop is no other agent", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		w.beforeStop("UPDATE identity_session_preferences SET stale_at_ms = COALESCE(stale_at_ms, 0) + 1")
		check(t, w, w.restart("worker"), pane,
			fakeAgentRecord{Name: "claude", Session: w.starts()[0].Session, Resumed: true, Model: "claude-opus-5-6", Effort: "medium"})
	})
	run("another agent in the record is never stopped", func(t *testing.T, w *restartWorld) {
		w.start("worker", "claude")
		w.beforeStop("UPDATE bindings SET runtime_start_identity = 'another process'")
		if status, refusal := w.detached("restart", "worker"); status != 1 || !strings.Contains(refusal, "nothing was stopped") {
			t.Fatalf("a restart that fails at once: %d %s", status, refusal)
		}
		member := w.member("worker")
		if member.Operation.State != "failed" || member.Operation.Reason != "The agent changed before the stop, so nothing was stopped." || len(w.ended()) != 0 {
			t.Fatalf("operation %+v, ended %+v", member.Operation, w.ended())
		}
	})
	// A hook of the agent that has just ended can still write until the start that
	// follows has its own launch (#9006). It changes only what the agent did last.
	for _, late := range []struct{ when, event string }{
		{"while the new agent is prepared", `UPDATE OF last_verified_at ON bindings WHEN EXISTS (SELECT 1 FROM identity_metadata
			WHERE key = 'member.operation' AND json_extract(value, '$.stopped') = 1
			AND NOT EXISTS (SELECT 1 FROM launch_observations WHERE created_at_ms > json_extract(value, '$.requestedAtMs')))`},
		{"when the old agent has just stopped", "UPDATE ON identity_metadata WHEN NEW.key = 'member.operation' AND json_extract(NEW.value, '$.stopped') = 1"},
	} {
		for _, options := range [][]string{nil, {"--driver", "codex"}, {"--new"}} {
			run(strings.Join(append([]string{"a late hook", late.when}, options...), " "), func(t *testing.T, w *restartWorld) {
				w.start("worker", "claude")
				w.between(late.event, "UPDATE identity_session_preferences SET driver_state = driver_state || ' '")
				member := w.restart("worker", options...)
				if member.Operation.State != "done" || len(w.starts()) != 2 || len(w.ended()) != 1 {
					t.Fatalf("operation %+v, starts %+v, ended %+v\n%s", member.Operation, w.starts(), w.ended(), w.screens())
				}
			})
		}
	}
	run("a record that never settles is no other agent", func(t *testing.T, w *restartWorld) {
		w.start("worker", "claude")
		store, err := storage.Open(w.ctx, w.root)
		if err != nil {
			t.Fatal(err)
		}
		defer store.Close()
		var id core.IdentityID
		if err := w.database().QueryRowContext(w.ctx, "SELECT id FROM identities WHERE name = 'worker'").Scan(&id); err != nil {
			t.Fatal(err)
		}
		app, changes := systemApplication(), 0
		app.store = readThenChanged{store, func() {
			changes++
			if _, err := w.database().ExecContext(w.ctx, "UPDATE identity_session_preferences SET stale_at_ms = ?", changes); err != nil {
				t.Error(err)
			}
		}}
		worker := restartWorker{app: app, root: w.root, id: id, operationID: "operation", self: ownNoticeProcess(w.ctx)}
		value, err := json.Marshal(core.MemberOperation{ID: worker.operationID, Kind: "restart", State: core.OperationStarting, Worker: worker.self})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.database().ExecContext(w.ctx, "INSERT INTO identity_metadata VALUES (?, 'member.operation', ?)", worker.id, string(value)); err != nil {
			t.Fatal(err)
		}
		view, err := worker.view(w.ctx)
		if err != nil {
			t.Fatal(err)
		}
		again, failure := worker.stop(w.ctx, view, false)
		if again || failure != nil || changes == 0 || len(w.ended()) != 1 {
			t.Fatalf("again %v, failure %+v, %d changes, ended %+v", again, failure, changes, w.ended())
		}
	})
	// A new pane has its own environment, so the conversation of an ended member
	// is looked for there, and the reason names a step that works.
	run("a missing conversation needs an explicit fresh start", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		session := w.starts()[0].Session
		w.quit("worker", pane)
		w.backAtShell(pane)
		w.forget(session)
		w.detached("restart", "worker")
		member := w.settled("worker", "failed", "done")
		if member.Operation.State != "failed" || !strings.Contains(member.Operation.Reason, "claude no longer has its conversation") || len(w.starts()) != 1 {
			t.Fatalf("operation %+v, starts %+v\n%s", member.Operation, w.starts(), w.screens())
		}
		w.run(0, "restart", "--new", "--", "worker")
		if member := w.settled("worker", "done", "failed"); member.Operation.State != "done" || member.Resume.Session == "" || member.Resume.Session == session || len(w.starts()) != 2 {
			t.Fatalf("fresh start %+v, launches %+v", member, w.starts())
		}
	})
	// Claude saves nothing before the first turn: there is nothing to continue,
	// and nothing to lose.
	run("an agent before its first turn starts a new conversation", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		session := w.starts()[0].Session
		w.forget(session)
		if text := w.run(0, "restart", "--effort", "high", "--", "worker"); !strings.Contains(text, "with a new conversation") {
			t.Errorf("restart said %q", text)
		}
		member, starts := w.settled("worker", "done", "failed"), w.starts()
		if member.Operation.State != "done" || member.Pane != pane || member.Resume.Session == session || len(starts) != 2 ||
			starts[1].Resumed || starts[1].Prompt != "" || starts[1].Effort != "high" || slices.ContainsFunc(w.records(), func(r fakeAgentRecord) bool { return r.Kind == "prompt" }) {
			t.Fatalf("member %+v operation %+v, log %+v", member, member.Operation, w.records())
		}
	})
	run("a lost conversation is not left behind unasked", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		session := w.starts()[0].Session
		w.turn("worker", pane)
		w.forget(session)
		status, text := w.detached("restart", "--effort", "high", "--", "worker")
		if member := w.member("worker"); status != 1 || !strings.Contains(text, "claude has no saved conversation of worker to continue. Nothing was stopped") ||
			member.Operation != nil || member.RunningDriver != "claude" || len(w.ended()) != 0 {
			t.Fatalf("restart %d: %s, member %+v, log %+v", status, text, member, w.records())
		}
		next := w.named(text)
		if next != "restart --effort high --new -- worker" {
			t.Fatalf("next step %q", next)
		}
		w.run(0, strings.Fields(next)...)
		if member := w.settled("worker", "done", "failed"); member.Operation.State != "done" || member.Pane != pane || member.Resume.Session == session {
			t.Fatalf("fresh start %+v, operation %+v", member, member.Operation)
		}
	})
	// The command knows another folder than the agent, whose own one counts.
	run("a conversation in the agent's own folder is continued from anywhere", func(t *testing.T, w *restartWorld) {
		pane := w.shell()
		w.say(pane, "export CLAUDE_CONFIG_DIR="+filepath.Join(w.dir, "own"))
		w.say(pane, w.tmt+" run --save worker claude")
		w.until("worker idle", func() bool { return w.member("worker").Session.Activity.State == "idle" })
		w.turn("worker", pane)
		session := w.starts()[0].Session
		if _, err := os.Stat(filepath.Join(w.dir, "own", "projects", "fake", session+".jsonl")); err != nil {
			t.Fatal(err)
		}
		member, starts := w.restart("worker"), w.starts()
		if member.Operation.State != "done" || member.Pane != pane || member.Resume.Session != session || len(starts) != 2 || !starts[1].Resumed {
			t.Fatalf("member %+v operation %+v, starts %+v", member, member.Operation, starts)
		}
	})
	// QA-164: an agent at its sign-in has told of no conversation and answers nothing.
	for _, tool := range []string{"claude", "codex"} {
		run(tool+" at its sign-in is replaced without a handoff", func(t *testing.T, w *restartWorld) {
			pane := w.shell()
			w.mode(tool+"-login", true)
			w.say(pane, w.tmt+" run --save worker "+tool)
			w.atSignIn("worker", pane, 1)
			w.mode(tool+"-login", false)
			if text := w.run(0, "restart", "--", "worker"); !strings.Contains(text, "with a new conversation") {
				t.Errorf("restart said %q", text)
			}
			member := w.settled("worker", "done", "failed", "needs_you")
			if starts := w.starts(); member.Operation.State != "done" || member.Pane != pane || len(starts) != 2 || starts[1].Prompt != "" {
				t.Fatalf("operation %+v, starts %+v\n%s", member.Operation, starts, w.screens())
			}
		})
	}
	// The old agent has nothing to add, but what the member has goes on.
	run("an agent that its shell holds suspended is kept", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		agent := w.agentOf(pane)
		stopped := func() bool { return strings.HasPrefix(w.system("/bin/ps", "-o", "stat=", "-p", agent), "T") }
		w.server.Run("send-keys", "-t", pane, "C-z")
		w.until("suspended", stopped)
		w.until("the shell has the terminal", func() bool {
			return !strings.Contains(w.run(0, "ls", "worker", "--json"), "holdsTerminal")
		})
		for _, options := range [][]string{nil, {"--new"}, {"--driver", "codex"}, {"--when-idle"}} {
			answer := w.run(5, append(append([]string{"restart", "--json"}, options...), "--", "worker")...)
			if !strings.Contains(answer, "worker is paused in pane "+pane+" (tmux)") || !strings.Contains(answer, "Nothing was stopped. Type fg there, then restart it.") ||
				!strings.Contains(answer, `"suggestion":"Go there with: `) {
				t.Fatalf("restart %v: %s", options, answer)
			}
		}
		if answer := w.run(1, "talk", "worker", "hello", "--json"); !strings.Contains(answer, `"code":"MEMBER_PAUSED"`) ||
			!strings.Contains(answer, "worker is paused. The request is queued.") || !strings.Contains(answer, "Go to it and type fg: ") {
			t.Fatalf("talk: %s", answer)
		}
		if !stopped() || len(w.starts()) != 1 || w.member("worker").Operation != nil {
			t.Fatalf("the refusal changed something: %+v, starts %+v", w.member("worker"), w.starts())
		}
		w.server.Run("send-keys", "-t", pane, "-l", "fg")
		w.server.Run("send-keys", "-t", pane, "Enter")
		w.until("the agent goes on", func() bool { return !stopped() })
		w.run(0, "restart", "--", "worker")
		w.until("restarted in its pane", func() bool { return len(w.starts()) == 2 && w.member("worker").Pane == pane })
	})
	run("a sign-in after a switch still starts from what the member has", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		w.mode("codex-login", true)
		w.quit("worker", pane)
		w.backAtShell(pane)
		w.say(pane, w.tmt+" resume --driver codex worker")
		w.atSignIn("worker", pane, 2)
		w.mode("codex-login", false)
		member := w.restart("worker")
		if starts := w.starts(); member.Operation.State != "done" || member.Pane != pane || member.RunningDriver != "codex" ||
			len(starts) != 3 || !strings.Contains(starts[2].Prompt, "Continue identity worker") {
			t.Fatalf("operation %+v, starts %+v\n%s", member.Operation, starts, w.screens())
		}
	})
	run("a sign-in of a member with notes starts from them", func(t *testing.T, w *restartWorld) {
		pane := w.shell()
		w.mode("claude-login", true)
		w.say(pane, w.tmt+" run --save worker claude")
		w.atSignIn("worker", pane, 1)
		notes := strings.TrimSpace(w.run(0, "notes", "path", "--identity", "worker"))
		if err := os.MkdirAll(filepath.Dir(notes), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(notes, []byte("next: the board"), 0600); err != nil {
			t.Fatal(err)
		}
		w.mode("claude-login", false)
		member := w.restart("worker")
		if starts := w.starts(); member.Operation.State != "done" || len(starts) != 2 || !strings.Contains(starts[1].Prompt, "Continue identity worker") {
			t.Fatalf("operation %+v, starts %+v\n%s", member.Operation, starts, w.screens())
		}
	})
	run("a sign-in that finishes just before the stop keeps its agent", func(t *testing.T, w *restartWorld) {
		pane := w.shell()
		w.mode("claude-login", true)
		w.say(pane, w.tmt+" run --save worker claude")
		w.atSignIn("worker", pane, 1)
		w.beforeStop(`UPDATE identity_session_preferences SET remembered_harness = 'claude', runtime_mode = 'default',
			provider_session_id = 'ed3e0815-19b0-468f-897d-c4217150d2df'`)
		var agent core.ProcessIncarnation
		if err := w.database().QueryRowContext(w.ctx, "SELECT runtime_pid, runtime_start_identity FROM bindings").Scan(&agent.PID, &agent.StartIdentity); err != nil {
			t.Fatal(err)
		}
		status, text := w.detached("restart", "worker")
		if member := w.settled("worker", "done", "failed"); status != 1 || !strings.Contains(text, "nothing was stopped") ||
			member.Operation.State != "failed" || !processAlive(w.ctx, &agent) || len(w.starts()) != 1 {
			t.Fatalf("restart %d: %s, member %+v, operation %+v", status, text, member, member.Operation)
		}
		// Its cleanup types into the agent, which reads once at the sign-in.
		w.mode("claude-login", false)
	})
	run("a first turn that begins just before the stop keeps its agent", func(t *testing.T, w *restartWorld) {
		w.start("worker", "claude")
		w.forget(w.starts()[0].Session)
		w.beforeStop(`UPDATE identity_session_preferences SET driver_state = json_set(driver_state, '$.activity.state', 'working')`)
		status, text := w.detached("restart", "worker")
		if member := w.settled("worker", "done", "failed"); status != 1 || !strings.Contains(text, "worker has begun its first turn since this restart was asked for. Nothing was stopped") ||
			member.Operation.State != "failed" || member.RunningDriver != "claude" || len(w.ended()) != 0 || len(w.starts()) != 1 {
			t.Fatalf("restart %d: %s, member %+v, operation %+v", status, text, member, member.Operation)
		}
		// Its conversation has begun, so the next step does not leave it.
		if next := w.named(text); next != "restart -- worker" {
			t.Errorf("next step %q", next)
		}
	})
	for _, asked := range []string{"", "--new"} {
		run(strings.TrimSpace("a first turn before a restart when idle ends first "+asked), func(t *testing.T, w *restartWorld) {
			w.start("one", "claude")
			pane := w.start("two", "claude")
			session := w.starts()[1].Session
			file := filepath.Join(w.dir, "claude", "projects", "fake", session+".jsonl")
			w.forget(session)
			w.mode("claude-slow", true)
			w.run(0, "restart", "--driver", "codex", "--", "one")
			w.settled("one", "handoff")
			w.run(0, strings.Fields("restart --when-idle "+asked+" -- two")...)
			w.settled("two", "queued")
			w.mode("claude-work", true)
			w.say(pane, "work")
			w.until("two working", func() bool { return w.member("two").Session.Activity.State == "working" })
			// Claude writes its file in the first turn.
			if err := os.WriteFile(file, nil, 0600); err != nil {
				t.Fatal(err)
			}
			w.mode("claude-slow", false)
			w.settled("one", "done")
			if member := w.settled("two", "waiting", "done", "failed"); member.Operation.State != "waiting" || len(w.starts()) != 3 {
				t.Fatalf("operation %+v, starts %+v", member.Operation, w.starts())
			}
			w.mode("claude-work", false)
			member, starts := w.settled("two", "done", "failed"), w.starts()
			last := starts[len(starts)-1]
			if member.Operation.State != "done" || member.Pane != pane || len(starts) != 4 || last.Resumed == (asked != "") ||
				(last.Session == session) == (asked != "") || strings.Contains(last.Prompt, "Continue identity two") != (asked != "") {
				t.Fatalf("operation %+v, starts %+v", member.Operation, starts)
			}
		})
	}
	run("a first turn just before the stop has a restart when idle wait", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		session := w.starts()[0].Session
		w.forget(session)
		w.beforeStop(`UPDATE identity_session_preferences SET driver_state = json_set(driver_state, '$.activity.state', 'working')`)
		w.run(0, "restart", "--when-idle", "--", "worker")
		if member := w.settled("worker", "waiting", "done", "failed"); member.Operation.State != "waiting" || len(w.ended()) != 0 {
			t.Fatalf("operation %+v", member.Operation)
		}
		database := w.database()
		for _, change := range []string{"DROP TRIGGER before_stop_INSERT", "DROP TRIGGER before_stop_UPDATE"} {
			if _, err := database.ExecContext(w.ctx, change); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(w.dir, "claude", "projects", "fake", session+".jsonl"), nil, 0600); err != nil {
			t.Fatal(err)
		}
		w.turn("worker", pane)
		member, starts := w.settled("worker", "done", "failed"), w.starts()
		if member.Operation.State != "done" || len(starts) != 2 || !starts[1].Resumed || starts[1].Session != session {
			t.Fatalf("operation %+v, starts %+v", member.Operation, starts)
		}
	})
	run("a failed start loses no conversation", func(t *testing.T, w *restartWorld) {
		w.start("worker", "claude")
		claude := w.starts()[0].Session
		w.mode("codex-die", true)
		w.requestFailedLaunch("worker", "codex", "--driver", "codex")
		member := w.settled("worker", "failed")
		if member.Operation.State != "failed" || !strings.HasPrefix(member.Operation.Reason, "codex ended before it was ready (exit status 1).") {
			t.Fatalf("operation %+v", member.Operation)
		}
		if text := w.run(0, "ls", "--", "worker"); !strings.Contains(text, "Try again: "+flavor.Binary+" restart --driver codex -- worker") {
			t.Errorf("the way back leaves out the change:\n%s", text)
		}
		w.mode("codex-die", false)
		if member = w.restart("worker"); member.Operation.State != "done" || member.RunningDriver != "codex" {
			t.Fatalf("again: %+v operation %+v", member, member.Operation)
		}
		if member = w.restart("worker", "--driver", "claude"); member.Operation.State != "done" || member.Resume.Session != claude {
			t.Fatalf("back: %+v operation %+v", member, member.Operation)
		}
	})
	run("a login is not a failure", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		w.mode("codex-login", true)
		w.run(0, "restart", "--driver", "codex", "--", "worker")
		if member := w.settled("worker", "needs_you", "failed", "done"); member.Operation.State != "needs_you" || member.Pane != pane {
			t.Fatalf("member %+v operation %+v", member, member.Operation)
		}
		w.say(pane, "")
		if member := w.settled("worker", "done", "failed"); member.Operation.State != "done" || member.RunningDriver != "codex" {
			t.Fatalf("answered: %+v operation %+v", member, member.Operation)
		}
	})
	run("a start is ready before its first turn", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		w.mode("claude-still", true)
		w.run(0, "restart", "--new", "--", "worker")
		if member := w.settled("worker", "done", "failed", "needs_you"); member.Operation.State != "done" {
			t.Fatalf("new conversation: %+v", member.Operation)
		}
		if member := w.restart("worker", "--driver", "codex"); member.Operation.State != "done" {
			t.Fatalf("codex: %+v", member.Operation)
		}
		// The remembered conversation alone is no sign of a start.
		w.mode("claude-login", true)
		w.run(0, "restart", "--driver", "claude", "--", "worker")
		if member := w.settled("worker", "needs_you", "failed", "done"); member.Operation.State != "needs_you" {
			t.Fatalf("login: %+v", member.Operation)
		}
		w.say(pane, "")
		if member := w.settled("worker", "done", "failed"); member.Operation.State != "done" || member.RunningDriver != "claude" {
			t.Fatalf("answered: %+v operation %+v", member, member.Operation)
		}
	})
	run("an unanswered handoff is asked once and does not hold it", func(t *testing.T, w *restartWorld) {
		pane := w.start("worker", "claude")
		w.mode("claude-silent", true)
		member := w.restart("worker", "--driver", "codex")
		asked := 0
		for _, record := range w.records() {
			if record.Name == "claude" && strings.Contains(record.Prompt, "switching the agent behind this identity") {
				asked++
			}
		}
		if member.Operation.State != "done" || member.Pane != pane || asked != 1 {
			t.Fatalf("member %+v operation %+v, asked %d", member, member.Operation, asked)
		}
	})
	run("members restart one after another past a failure", func(t *testing.T, w *restartWorld) {
		for _, name := range []string{"one", "two"} {
			w.start(name, "claude")
		}
		w.start("three", "codex")
		w.mode("claude-die", true)
		replaced := w.replacedAtOnce()
		for _, name := range []string{"one", "two"} {
			w.requestFailedLaunch(name, "claude", "--effort", "high")
		}
		w.run(0, "restart", "--effort", "high", "--", "three")
		for name, want := range map[string]string{"one": "failed", "two": "failed", "three": "done"} {
			if member := w.settled(name, "done", "failed"); member.Operation.State != want {
				t.Errorf("%s: %+v", name, member.Operation)
			}
		}
		if members, most := replaced(); members != 3 || most != 1 {
			t.Fatalf("%d members were replaced, up to %d at once", members, most)
		}
		w.mode("claude-die", false)
		if member := w.restart("one"); member.Operation.State != "done" || member.Resume.Model != "claude-opus-5-6" {
			t.Fatalf("retried: %+v operation %+v", member, member.Operation)
		}
	})
}
