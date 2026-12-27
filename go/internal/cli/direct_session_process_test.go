//go:build (darwin || linux) && !trial

package cli

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
)

// These calls originate in a provider launched directly by the user. The
// provider-named parent and tool subprocess are real. Only the model is absent.
const directFirst = "01234567-89ab-7cde-8fab-0123456789ab"
const directNext = "01234567-89ab-7cde-8fab-0123456789ac"

func TestDirectSessionProcess(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		cases := []string{"unbound", "bound-shell", "main", "hook-primary"}
		if provider == "claude" {
			cases = append(cases, "spoofed-pid", "output-first", "busy-store", "slow-moment")
		} else {
			cases = append(cases, "held-index", "unknown-header", "subagent", "hook-subagent", "hook-unknown-header", "fresh", "remembered", "hook-switch")
		}
		for _, kind := range cases {
			t.Run(provider+"/"+kind, func(t *testing.T) {
				t.Parallel()
				runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
					p := w.providerScenario()
					d := directSession{providerScenario: p, provider: provider, kind: kind, home: t.TempDir(), pane: p.shell()}
					if kind == "unbound" {
						d.id = field(p.owner().jsonCommand("identity", "create", "Direct"), "identity.id").(string)
					} else {
						d.id = p.owner().jsonCommand("add", d.pane, "Direct", "-s")["id"].(string)
					}
					switch kind {
					case "bound-shell", "unbound":
						d.refuse()
					case "fresh", "remembered", "hook-switch":
						d.turnover()
					case "output-first":
						d.outputFirst()
					case "busy-store":
						d.busyStore()
					case "slow-moment":
						d.slowMoment()
					default:
						d.discover()
					}
				})
			})
		}
	}
}

type directSession struct {
	*providerScenario
	provider, kind, home, pane, id string
}

func (d directSession) wrapper(script string) string {
	path := filepath.Join(d.home, "tool")
	linkFixtureScript(d.w.t, path, "#!/bin/sh\n"+script)
	return path
}
func (d directSession) tool() string {
	env := ""
	if d.provider == "claude" {
		pid := "$PPID"
		if d.kind == "spoofed-pid" {
			pid = "1"
		}
		env = "export CLAUDE_PID=" + pid + "\n"
	}
	return d.wrapper(env + "exec " + shellWord(d.w.executable) + " \"$@\"\n")
}

func (d directSession) calls(tool string, steps []map[string]any, checks map[string]func(), env ...string) []scenarioResult {
	t := d.w.t
	t.Helper()
	script, report := d.writeScenario("provider", steps)
	argv := append([]string{"env", "CODEX_SQLITE_HOME=" + filepath.Join(d.home, ".codex")}, env...)
	r := d.launchIn(d.pane, d.home, report, checks, append(argv, d.runtime[d.provider], tool, script, report)...)
	if len(r) != len(steps) || d.exitStatus(strings.TrimSuffix(report, ".json")+".log") != "0" {
		t.Fatal(r)
	}
	for i, v := range r {
		if v.Code == nil || *v.Code != 0 {
			t.Fatalf("call %d: %+v", i, v)
		}
	}
	return r
}

func (d directSession) remembered() any {
	rows := d.w.rows("SELECT provider_session_id FROM identity_session_preferences WHERE identity_id=" + sqlText(d.id))
	if len(rows) == 0 {
		return nil
	}
	return rows[0]["provider_session_id"]
}

func (d directSession) resume(session any) {
	t := d.w.t
	caller := d.callerIn(d.pane)
	argv := filepath.Join(d.home, "args")
	if session != nil {
		bin := filepath.Join(d.home, "bin")
		linkFixtureScript(t, filepath.Join(bin, d.provider), "#!/bin/sh\nprintf '%s\\000' \"$@\" > "+shellWord(argv)+"\n")
		caller.env["PATH"] = bin + ":" + caller.env["PATH"]
	}
	res := caller.run("resume", "Direct")
	if session == nil {
		if res.ExitCode != 1 || !strings.Contains(string(res.Stderr), "Direct has no remembered session to resume.") {
			t.Fatalf("resume %d: %s", res.ExitCode, res.Stderr)
		}
		return
	}
	if res.ExitCode != 0 {
		t.Fatalf("resume %d: %s", res.ExitCode, res.Stderr)
	}
	args := strings.Split(strings.TrimSuffix(string(mustRead(t, argv)), "\x00"), "\x00")
	if d.provider == "claude" {
		if len(args) < 2 || args[0] != "--resume" || args[1] != session {
			t.Fatal(args)
		}
	} else if len(args) != 5 || args[0] != "resume" || args[1] != "-c" || !strings.HasPrefix(args[2], "hooks=") || args[3] != session || args[4] != "--no-daemon" {
		t.Fatal(args)
	}
}

func (d directSession) refuse() {
	t := d.w.t
	key := "CODEX_THREAD_ID"
	if d.provider == "claude" {
		key = "CLAUDE_CODE_SESSION_ID"
	}
	if d.kind == "bound-shell" {
		env := d.paneEnv(d.home)
		env[key] = directFirst
		log := filepath.Join(d.home, "bound.log")
		d.typeCommand(d.pane, env, log, d.tool(), "config", "show", "--json")
		if d.exitStatus(log) != "0" {
			t.Fatal(string(mustRead(t, log)))
		}
		jsonObject(t, strings.TrimSuffix(string(mustRead(t, log)), "exit 0\n"))
	} else {
		step := map[string]any{"args": []string{"config", "show", "--json"}}
		for _, r := range d.calls(d.tool(), []map[string]any{step, step}, nil, key+"="+directFirst) {
			jsonObject(t, r.Stdout)
			if strings.Contains(r.Stderr, "caller session not recorded") {
				t.Fatal(r.Stderr)
			}
		}
		if _, err := os.Stat(filepath.Join(d.w.root, "caller-session-refusals.json")); !os.IsNotExist(err) {
			t.Fatal("unbound refusal cache", err)
		}
	}
	if got := d.remembered(); got != nil {
		t.Fatal(got)
	}
	d.resume(nil)
}

// Reproduce the captured provider schema, including its primary key and
// nullability. An exclusive transaction stays open only for the held-index row.
func (d directSession) index(sessions ...string) {
	t := d.w.t
	captured := jsonObject(t, string(mustRead(t, "testdata/runtime/codex-caller-session.json")))
	dir := filepath.Join(d.home, ".codex")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(dir, "state_5.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	exec := func(stmt string, args ...any) {
		if _, err := db.ExecContext(d.w.ctx, stmt, args...); err != nil {
			t.Fatal(err)
		}
	}
	var columns []string
	for _, v := range field(captured, "index.columns").([]any) {
		col := v.(map[string]any)
		def := fmt.Sprint(col["name"], " ", col["type"])
		if col["notNull"] == float64(1) {
			def += " NOT NULL"
		}
		if col["primaryKey"] == float64(1) {
			def += " PRIMARY KEY"
		}
		if col["type"] == "TEXT" {
			def += " DEFAULT ''"
		} else {
			def += " DEFAULT 0"
		}
		columns = append(columns, def)
	}
	exec("CREATE TABLE threads (" + strings.Join(columns, ",") + ")")
	for _, session := range sessions {
		path := filepath.Join(dir, "sessions", session+".jsonl")
		header := captured["header"].(map[string]any)
		payload := header["payload"].(map[string]any)
		payload["id"], payload["session_id"] = session, session
		if strings.HasSuffix(d.kind, "unknown-header") {
			header["type"] = "new-unknown-shape"
		}
		if strings.HasSuffix(d.kind, "subagent") {
			payload["source"] = map[string]any{"subagent": map[string]any{"parent_thread_id": "parent"}}
		}
		writeFixture(t, path, string(mustJSON(t, header))+"\nignored transcript record\n")
		exec("INSERT INTO threads (id,rollout_path,source) VALUES (?,?,?)", session, path, "cli")
	}
	if d.kind == "held-index" {
		exec("BEGIN EXCLUSIVE")
		t.Cleanup(func() { db.Exec("ROLLBACK") })
	}
}

func (d directSession) start() map[string]any {
	return map[string]any{"args": []string{"__hook", d.provider}, "input": map[string]any{"hook_event_name": "SessionStart", "session_id": directNext, "source": "startup"}}
}

func (d directSession) discover() {
	t := d.w.t
	receiver := field(d.owner().jsonCommand("identity", "create", "Receiver"), "identity.id").(string)
	hook := strings.HasPrefix(d.kind, "hook-")
	session := directFirst
	if d.provider == "codex" && d.kind == "hook-primary" {
		session = directNext
	}
	var want any
	if hook {
		want = directNext
	} else if d.kind == "main" {
		want = session
	}
	env := []string{"CLAUDE_CODE_SESSION_ID=" + session, "CLAUDECODE=1"}
	if d.provider == "codex" {
		d.index(session)
		env = []string{"CODEX_THREAD_ID=" + session}
	}
	bad := strings.HasSuffix(d.kind, "unknown-header")
	if bad {
		env = append(env, "TMT_CALLER_SESSION_DEBUG=1")
	}
	checkpoint := filepath.Join(d.home, "calls-complete")
	steps := []map[string]any{
		{"args": []string{"whoami", "--json"}},
		{"args": []string{"talk", "Receiver", "Direct provider request", "--detach", "--json"}},
		{"args": []string{"whoami", "--json"}, "checkpoint": checkpoint},
	}
	if hook {
		steps = append([]map[string]any{d.start()}, steps...)
	}
	calls := d.calls(d.tool(), steps, map[string]func(){checkpoint: func() {
		waitWithin(t, 5*time.Second, "provider session", func() bool { return d.remembered() == want })
		if got := d.remembered(); got != want {
			t.Fatal(got)
		}
		rows := d.w.rows("SELECT originator_kind,originator_identity_id,recipient_identity_id,message_text FROM request_attempts")
		if len(rows) != 1 {
			t.Fatal(rows)
		}
		requireSubset(t, rows[0], map[string]any{"originator_kind": "verified", "originator_identity_id": d.id, "recipient_identity_id": receiver, "message_text": "Direct provider request"})
	}}, env...)
	if hook {
		calls = calls[1:]
	}
	if want == nil || d.kind == "hook-subagent" || d.kind == "hook-unknown-header" {
		cache := jsonObject(t, string(mustRead(t, filepath.Join(d.w.root, "caller-session-refusals.json"))))
		entries := cache["entries"].([]any)
		if cache["version"] != float64(2) || len(entries) != 1 {
			t.Fatal(cache)
		}
		key := entries[0].(map[string]any)["key"].(map[string]any)
		requireSubset(t, key, map[string]any{"harness": d.provider, "session": session})
		target := key["target"].(map[string]any)
		if _, ok := target["binding"]; !ok || len(target) != 1 {
			t.Fatal(target)
		}
	}
	for _, r := range calls {
		if bad && !strings.Contains(r.Stderr, "caller session not recorded: provider-header-shape") || !bad && strings.Contains(r.Stderr, "caller session not recorded") {
			t.Fatal(r.Stderr)
		}
	}
	requireSubset(t, jsonObject(t, calls[0].Stdout), map[string]any{"id": d.id, "name": "Direct"})
	requireSubset(t, jsonObject(t, calls[1].Stdout), map[string]any{"status": "queued"})
	d.resume(want)
}

func (d directSession) turnover() {
	t := d.w.t
	d.index(directFirst, directNext)
	if d.kind == "remembered" {
		d.w.mutate("INSERT INTO identity_session_preferences (identity_id,preferred_harness,remembered_harness,runtime_mode,provider_session_id) VALUES (" + sqlText(d.id) + ",'codex','codex','embedded'," + sqlText(directFirst) + ")")
	}
	tool := d.wrapper("export CODEX_THREAD_ID=\"$1\"\nshift\nexec " + shellWord(d.w.executable) + " \"$@\"\n")
	var steps []map[string]any
	var addresses []string
	add := func(id string) {
		steps = append(steps, map[string]any{"args": []string{id, "ls", "--json"}})
		addresses = append(addresses, id)
	}
	if d.kind == "hook-switch" {
		start := d.start()
		start["args"] = []string{directNext, "__hook", "codex"}
		steps = append(steps, start)
		add(directNext)
	}
	for _, id := range []string{directFirst, directFirst, directNext} {
		steps = append(steps, map[string]any{"args": []string{id, "config", "show", "--json"}})
		add(id)
	}
	checkpoint := filepath.Join(d.home, "complete")
	steps = append(steps, map[string]any{"args": []string{directNext, "whoami", "--json"}, "checkpoint": checkpoint})
	var rows []map[string]any
	calls := d.calls(tool, steps, map[string]func(){checkpoint: func() {
		rows = d.w.rows("SELECT b.observed_provider_session_id AS observed,p.provider_session_id AS remembered,b.last_transition AS transition FROM bindings b JOIN identity_session_preferences p ON p.identity_id=b.identity_id WHERE b.identity_id=" + sqlText(d.id))
	}}, "TMT_CALLER_SESSION_DEBUG=1")
	for _, r := range calls {
		if strings.Contains(r.Stderr, "caller session not recorded") {
			t.Fatal(r.Stderr)
		}
	}
	if len(rows) != 1 {
		t.Fatal(rows)
	}
	requireSubset(t, rows[0], map[string]any{"observed": directNext, "remembered": directNext, "transition": "resumed"})
	for i, id := range addresses {
		listed := jsonObject(t, calls[2*i+1].Stdout)["identities"].([]any)
		if !slices.ContainsFunc(listed, func(row any) bool { m := row.(map[string]any); return m["id"] == d.id && m["address"] == "codex:"+id }) {
			t.Fatal(listed)
		}
	}
}

// The first tmux probe cannot return until the parent has read valid JSON
// from the CLI's stdout. The final remembered session proves it was admitted.
func (d directSession) outputFirst() {
	t := d.w.t
	bin := filepath.Join(d.home, "bin")
	real, ok := invoke.FindExecutable("tmux", d.paneEnv(d.home)["PATH"])
	if !ok {
		t.Fatal("tmux not found")
	}
	entered, release, output := filepath.Join(d.home, "entered"), filepath.Join(d.home, "release"), filepath.Join(d.home, "output")
	linkFixtureScript(t, filepath.Join(bin, "tmux"), fmt.Sprintf(`#!/bin/sh
if mkdir %s 2>/dev/null; then
  i=0
  while [ ! -e %s ]; do
    i=$((i+1)); [ "$i" -lt 200 ] || exit 1
    sleep 0.01
  done
fi
exec %s "$@"
`, shellWord(entered), shellWord(release), shellWord(real)))
	tool := d.wrapper("export CLAUDE_PID=$PPID\n" + shellWord(d.w.executable) + " config show --json > " + shellWord(output) + " || exit $?\ncat " + shellWord(output) + "\n")
	scenario, report := d.writeScenario("first", []map[string]any{{"args": []string{}}})
	env := d.paneEnv(d.home)
	env["PATH"] = bin + ":" + env["PATH"]
	env["CLAUDE_CODE_SESSION_ID"] = directFirst
	log := filepath.Join(d.home, "probe.log")
	d.typeCommand(d.pane, env, log, d.runtime[d.provider], tool, scenario, report)
	waitWithin(t, 5*time.Second, "complete JSON before probe", func() bool { data, _ := os.ReadFile(output); return json.Valid(data) })
	writeFixture(t, release, "continue")
	if d.exitStatus(log) != "0" {
		t.Fatal(string(mustRead(t, log)))
	}
	if _, err := os.Stat(entered); err != nil {
		t.Fatal(err)
	}
	r := readScenarioReport(t, report)
	if len(r) != 1 || r[0].Code == nil || *r[0].Code != 0 || strings.Contains(r[0].Stderr, "caller session not recorded") {
		t.Fatal(r)
	}
	jsonObject(t, r[0].Stdout)
	if got := d.remembered(); got != directFirst {
		t.Fatal(got)
	}
}

// outOfTime is what a command says when its 500 ms ran out before it recorded
// the session.
const outOfTime = "warning: caller session not recorded: budget\n"

// recording is the environment of commands that find the tmux in bin and say why
// they did not record the session.
func (d directSession) recording(bin string) []string {
	return []string{"PATH=" + bin + ":" + d.paneEnv(d.home)["PATH"], "CLAUDE_CODE_SESSION_ID=" + directFirst, "CLAUDECODE=1", "TMT_CALLER_SESSION_DEBUG=1"}
}

// slowMoment: tmux answers too late once. That command records nothing and says
// so; the next one of the same agent records the session. A third one stands by
// for a machine that is slow at the second, too.
func (d directSession) slowMoment() {
	t := d.w.t
	bin := filepath.Join(d.home, "bin")
	real, ok := invoke.FindExecutable("tmux", d.paneEnv(d.home)["PATH"])
	if !ok {
		t.Fatal("tmux not found")
	}
	slow := filepath.Join(d.home, "slow")
	linkFixtureScript(t, filepath.Join(bin, "tmux"), fmt.Sprintf(`#!/bin/sh
case "$(ps -o args= -p "$PPID")" in *--caller-session*)
  if mkdir %s 2>/dev/null; then sleep 1; fi ;;
esac
exec %s "$@"
`, shellWord(slow), shellWord(real)))
	next := filepath.Join(d.home, "next")
	args := []string{"whoami", "--json"}
	calls := d.calls(d.tool(), []map[string]any{{"args": args}, {"args": args, "checkpoint": next}, {"args": args}},
		map[string]func(){next: func() {
			if got := d.remembered(); got != nil {
				t.Fatal("the slow command recorded", got)
			}
		}}, d.recording(bin)...)
	if _, err := os.Stat(slow); err != nil || calls[0].Stderr != outOfTime {
		t.Fatalf("slow tmux %v, command said %q", err, calls[0].Stderr)
	}
	said := calls[1].Stderr
	if said == outOfTime {
		said = calls[2].Stderr
	}
	if got := d.remembered(); said != "" || got != directFirst {
		t.Fatalf("session %v, next command said %q", got, said)
	}
}

// busyStore: another program writes from the moment that the session is
// recorded until the agent's command is over. The start options are known all
// the same, also when the agent ends right after.
func (d directSession) busyStore() {
	t := d.w.t
	bin := filepath.Join(d.home, "bin")
	real, ok := invoke.FindExecutable("tmux", d.paneEnv(d.home)["PATH"])
	if !ok {
		t.Fatal("tmux not found")
	}
	// The label of the pane is written right after the session.
	recorded := filepath.Join(d.home, "recorded")
	linkFixtureScript(t, filepath.Join(bin, "tmux"), fmt.Sprintf(`#!/bin/sh
case "$*" in *set-option*%s*)
  if [ ! -e %[2]s ]; then
    printf ready > %[2]s
    i=0
    while [ "$(cat %[2]s)" != continue ] && [ "$i" -lt 200 ]; do i=$((i+1)); sleep 0.01; done
  fi ;;
esac
exec %[3]s "$@"
`, tmux.BadgeOption, shellWord(recorded), shellWord(real)))
	db, err := sql.Open("sqlite", d.w.database)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	writer, err := db.Conn(d.w.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	held := false
	hold := func() {
		if got := d.remembered(); got != directFirst {
			t.Fatal("the session is not recorded yet:", got)
		}
		if _, err := writer.ExecContext(d.w.ctx, "BEGIN IMMEDIATE"); err != nil {
			t.Fatal(err)
		}
		held = true
	}
	// When the time runs out between the session and the label, the command ends
	// right after the session: the options have to be known then, too.
	d.mayMiss = recorded
	tool, whoami := d.tool(), []map[string]any{{"args": []string{"whoami", "--json"}}}
	said := d.calls(tool, whoami, map[string]func(){recorded: hold}, d.recording(bin)...)[0].Stderr
	if said == outOfTime {
		// A slow machine: nothing was recorded, so the case has not begun.
		for _, old := range []string{"provider-report.json", "provider-report.log"} {
			if err := os.Remove(filepath.Join(d.w.sandbox, old)); err != nil {
				t.Fatal(err)
			}
		}
		said = d.calls(tool, whoami, map[string]func(){recorded: hold}, d.recording(bin)...)[0].Stderr
	}
	if got := d.remembered(); said != "" || got != directFirst {
		t.Fatalf("session %v, command said %q", got, said)
	}
	if held {
		if _, err := writer.ExecContext(d.w.ctx, "ROLLBACK"); err != nil {
			t.Fatal(err)
		}
	}
	d.resume(directFirst)
}
