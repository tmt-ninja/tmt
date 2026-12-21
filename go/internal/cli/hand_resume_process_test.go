//go:build darwin || linux

package cli

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Complement TestHandResumeMatchesNative with the exact process observations
// formerly made by the tmux arm of hand-resume.e2e.test.ts.
func TestHandResumeProcess(t *testing.T) {
	if flavor.Trial {
		t.Skip("provider hooks require the full CLI")
	}
	for _, provider := range []string{"claude", "codex"} {
		for _, scenario := range []string{"A-adopt", "B-this", "B-name", "B-add", "C-nested", "C-pane-process", "D-stopped", "E-other-driver"} {
			t.Run(provider+"/"+scenario, func(t *testing.T) {
				t.Parallel()
				runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
					p := w.providerScenario()
					home, err := filepath.EvalSymlinks(t.TempDir())
					if err != nil {
						t.Fatal(err)
					}
					switch scenario {
					case "A-adopt":
						p.handTurn(provider, home)
					case "B-this", "B-name", "B-add":
						p.handBind(provider, home, strings.TrimPrefix(scenario, "B-"))
					case "C-nested", "C-pane-process":
						p.handRefused(provider, home, scenario == "C-nested")
					case "D-stopped":
						p.handStopped(provider, home)
					case "E-other-driver":
						p.handOther(provider, home)
					}
				})
			})
		}
	}
}

func requireHandResults(t *testing.T, results []scenarioResult, count int) {
	t.Helper()
	if len(results) != count {
		t.Fatalf("got %d results, want %d", len(results), count)
	}
	for i, r := range results {
		if r.Code == nil {
			t.Fatalf("step %d did not exit: %+v", i, r)
		}
		if *r.Code != 0 {
			t.Fatalf("step %d exited %d: %+v", i, *r.Code, r)
		}
	}
}

func handRow(t *testing.T, result scenarioResult) map[string]any {
	t.Helper()
	for _, v := range jsonObject(t, result.Stdout)["identities"].([]any) {
		row := v.(map[string]any)
		if row["name"] == "Hand Reader" {
			return row
		}
	}
	t.Fatal("Hand Reader missing", result)
	return nil
}

func handCommand(args ...string) map[string]any {
	return map[string]any{"args": append(args, "--json")}
}

func handStart(provider, session string) map[string]any {
	return map[string]any{"args": []string{"__hook", provider}, "input": map[string]any{"hook_event_name": "SessionStart", "session_id": session, "source": "resume"}}
}

func (p *providerScenario) handTurn(provider, home string) {
	t := p.w.t
	id := field(p.owner().jsonCommand("identity", "create", "Hand Reader"), "identity.id").(string)
	path := filepath.Join(home, ".claude", "projects", "hand", probeNewSession+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	final := jsonObject(t, string(mustRead(t, "testdata/runtime/claude-assistant-usage.jsonl")))
	final["sessionId"] = probeNewSession
	final["message"].(map[string]any)["content"] = []any{map[string]any{"type": "text", "text": "hand-resumed final"}}
	writeFixture(t, path, string(mustJSON(t, final))+"\n")
	hook := func(event, session, source string) map[string]any {
		input := map[string]any{"hook_event_name": event, "session_id": session, "source": source, "reason": "other", "turn_id": "verified-turn", "last_assistant_message": "hand-resumed final"}
		if provider == "claude" {
			input["transcript_path"] = path
		}
		step := map[string]any{"args": []string{"__hook", provider}, "input": input}
		if event == "Stop" {
			return p.flushStep(step)
		}
		return step
	}
	ls := handCommand("ls")
	steps := []map[string]any{
		handCommand("name", "Hand Reader", "-s"),
		hook("SessionStart", probeOldSession, "startup"), ls,
		hook("SessionStart", probeNewSession, "startup"), ls,
		hook("SessionEnd", probeOldSession, "startup"), hook("SessionStart", probeNewSession, "resume"), ls,
		hook("UserPromptSubmit", probeNewSession, "startup"), ls,
		hook("Stop", probeNewSession, "startup"), ls,
		{"args": []string{"api"}, "input": map[string]any{"version": 1, "operation": "responses.recent", "input": map[string]any{"identityId": id}}},
	}
	if flavor.NativeCompatible {
		steps = append([]map[string]any{handCommand("setup", provider, "--usage", "--yes")}, steps...)
	} else {
		// Standalone refuses setup. Supply its owned Stop entry in the private home.
		installTurnEndHook(t, p.w, provider, home)
	}
	scenario, report := p.writeScenario(provider, steps)
	r := p.launch(home, report, nil, "env", "PATH="+filepath.Dir(p.w.executable)+":"+p.paneEnv(home)["PATH"], p.runtime[provider], p.w.executable, scenario, report)
	requireHandResults(t, r, len(steps))
	if flavor.NativeCompatible {
		r = r[1:]
	}
	initial := handRow(t, r[2])
	requireSubset(t, initial, map[string]any{"id": id, "resume.session": probeOldSession})
	for _, index := range []int{4, 7} {
		requireSubset(t, handRow(t, r[index]), map[string]any{"id": id, "pane": initial["pane"], "resume.session": probeNewSession, "session.unbound": false})
	}
	output := jsonObject(t, r[3].Stdout)
	requireSubset(t, output, map[string]any{"hookSpecificOutput.hookEventName": "SessionStart"})
	if !strings.Contains(field(output, "hookSpecificOutput.additionalContext").(string), id) {
		t.Fatal(output)
	}
	requireSubset(t, handRow(t, r[9]), map[string]any{"session.activity.state": "working"})
	requireSubset(t, handRow(t, r[11]), map[string]any{"session.activity.state": "idle"})
	requireSubset(t, onlyItem(t, jsonObject(t, r[12].Stdout)), map[string]any{"text": "hand-resumed final", "sessionId": probeNewSession})
}

// Build the captured Codex rollout and matching thread index in a private
// home. CODEX_THREAD_ID alone cannot prove the caller's session.
func handRollout(t *testing.T, home string) string {
	var captured struct {
		Environment map[string]string
		Header      json.RawMessage
		Index       struct {
			Columns []struct {
				Name, Type          string
				NotNull, PrimaryKey int
			}
			Row struct{ Source string }
		}
	}
	if err := json.Unmarshal(mustRead(t, "testdata/runtime/codex-caller-session.json"), &captured); err != nil {
		t.Fatal(err)
	}
	session := captured.Environment["CODEX_THREAD_ID"]
	dir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(filepath.Join(dir, "sessions"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "sessions", "root.jsonl")
	writeFixture(t, path, string(mustJSON(t, captured.Header))+"\n")
	db, err := sql.Open("sqlite", filepath.Join(dir, "state_5.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var columns []string
	for _, col := range captured.Index.Columns {
		def := col.Name + " " + col.Type
		if col.NotNull != 0 {
			def += " NOT NULL"
		}
		if col.PrimaryKey != 0 {
			def += " PRIMARY KEY"
		}
		if col.Type == "TEXT" {
			def += " DEFAULT ''"
		} else {
			def += " DEFAULT 0"
		}
		columns = append(columns, def)
	}
	if _, err := db.Exec("CREATE TABLE threads (" + strings.Join(columns, ",") + ")"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO threads (id,rollout_path,source) VALUES (?,?,?)", session, path, captured.Index.Row.Source); err != nil {
		t.Fatal(err)
	}
	return session
}

func (p *providerScenario) handBind(provider, home, command string) {
	t := p.w.t
	pane := p.shell()
	session := handRollout(t, home)
	env := p.paneEnv(home)
	peer := filepath.Join(home, "peer.sh")
	marker := "export CODEX_THREAD_ID=" + shellWord(session)
	if provider == "claude" {
		marker = "export CLAUDE_PID=$PPID CLAUDE_CODE_SESSION_ID=" + shellWord(session)
	}
	// The provider owns the session. Its tool calls both commands in order.
	writeFixture(t, peer, "set -eu\n"+marker+"\n\"$CLI\" \"$@\" > \"$HOME/bound\"\n\"$CLI\" ls --json > \"$HOME/listed\"\n")
	env["CLI"] = p.w.executable
	// The CLI world sets a separate SQLite home. Point it at this rollout.
	env["CODEX_SQLITE_HOME"] = env["CODEX_HOME"]
	env["TMT_TEST_CLAUDE_NODE"] = "/bin/sh"
	env["TMT_TEST_CLAUDE_MOCK"] = peer
	// Diagnostic only: logs caller-session refusal layer to tool.log (#8574).
	env["TMT_CALLER_SESSION_DEBUG"] = "1"
	args := []string{p.runtime[provider], command}
	if command == "add" {
		args = append(args, pane)
	}
	log := filepath.Join(home, "tool.log")
	p.typeCommand(pane, env, log, append(args, "Hand Reader", "--json")...)
	if p.exitStatus(log) != "0" {
		t.Fatal(string(mustRead(t, log)))
	}
	bound := jsonObject(t, string(mustRead(t, filepath.Join(home, "bound"))))
	listedRaw := string(mustRead(t, filepath.Join(home, "listed")))
	if got := field(bound, "session.unbound"); got != false {
		t.Logf("bound=%v listed=%s tool.log=%s", bound, listedRaw, string(mustRead(t, log)))
		t.Logf("bindings=%v", p.w.rows("SELECT b.id,b.runtime_state,b.runtime_pid,b.observed_provider_session_id,b.runtime_start_refusal,p.remembered_harness,p.provider_session_id FROM bindings b LEFT JOIN identity_session_preferences p ON p.identity_id=b.identity_id"))
	}
	requireSubset(t, bound, map[string]any{"session.unbound": false})
	listed := handRow(t, scenarioResult{Stdout: listedRaw})
	requireSubset(t, listed, map[string]any{"id": bound["id"], "resume.session": session, "session.unbound": false})
}

func (p *providerScenario) handRefused(provider, home string, nested bool) {
	t := p.w.t
	// Pass argv separately so tmux starts the shell directly. A single
	// command string can leave an outer sh -c holding the pane PID on Linux.
	pane := strings.TrimSpace(p.server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-c", p.w.sandbox, "/bin/sh", "-i"))
	id := p.owner().jsonCommand("add", pane, "Hand Reader", "-s")["id"]
	scenario, report := p.writeScenario(provider, []map[string]any{handStart(provider, probeNewSession), handCommand("ls")})
	args := []string{p.runtime[provider], p.w.executable, scenario, report}
	var results []scenarioResult
	if nested {
		script := filepath.Join(home, "nested.sh")
		writeFixture(t, script, "unset TMT_TEST_CLAUDE_NODE TMT_TEST_CLAUDE_MOCK\nexec \"$@\"\n")
		prefix := []string{"env", "TMT_TEST_CLAUDE_NODE=/bin/sh", "TMT_TEST_CLAUDE_MOCK=" + script, p.runtime[provider]}
		results = p.launchIn(pane, home, report, nil, append(prefix, args...)...)
	} else {
		p.handShell(pane, home, args, "exec ", "")
		waitWithin(t, 15*time.Second, "pane provider report", func() bool { _, err := os.Stat(report); return err == nil })
		results = readScenarioReport(t, report)
	}
	requireHandResults(t, results, 2)
	if results[0].Stdout != "" {
		t.Fatal(results)
	}
	row := handRow(t, results[1])
	requireSubset(t, row, map[string]any{"id": id, "session.unbound": true})
	if row["resume"] != nil {
		t.Fatal(row)
	}
}

// The pane shell must either become the provider (C) or keep the first
// provider as a background job while admitting another caller (D).
func (p *providerScenario) handShell(pane, home string, args []string, prefix, suffix string) {
	env := p.paneEnv(home)
	words := []string{"env"}
	for _, key := range slices.Sorted(maps.Keys(env)) {
		words = append(words, shellWord(key+"="+env[key]))
	}
	for _, arg := range args {
		words = append(words, shellWord(arg))
	}
	path := filepath.Join(home, "launch.sh")
	writeFixture(p.w.t, path, prefix+strings.Join(words, " ")+suffix+"\n")
	p.server.Run("send-keys", "-t", pane, "-l", ". "+shellWord(path))
	p.server.Run("send-keys", "-t", pane, "Enter")
}

func (p *providerScenario) handStopped(provider, home string) {
	t := p.w.t
	pane := p.shell()
	checkpoint := filepath.Join(home, "checkpoint")
	ls := handCommand("ls")
	ls["checkpoint"] = checkpoint
	old, report := p.writeScenario("old", []map[string]any{handCommand("name", "Hand Reader", "-s"), handStart(provider, probeOldSession), ls})
	p.handShell(pane, home, []string{p.runtime[provider], p.w.executable, old, report}, "", " & old=$!")
	waitWithin(t, 15*time.Second, "provider checkpoint", func() bool { data, _ := os.ReadFile(checkpoint); return string(data) == "ready" })
	row := p.w.rows("SELECT runtime_pid,observed_provider_session_id FROM bindings JOIN identities ON identities.id=bindings.identity_id WHERE identities.name='Hand Reader'")[0]
	if row["observed_provider_session_id"] != probeOldSession {
		t.Fatal(row)
	}
	pid := row["runtime_pid"].(int64)
	args := p.w.tool("/bin/ps", "-p", fmt.Sprint(pid), "-o", "args=")
	if pid <= 1 || args.ExitCode != 0 || !strings.Contains(string(args.Stdout), old) || !strings.Contains(string(args.Stdout), p.runtime[provider]) {
		t.Fatal("unowned provider", pid)
	}
	func() {
		p.w.signal(pid, "STOP")
		defer func() { p.w.signal(pid, "CONT"); writeFixture(t, checkpoint, "continue") }()
		waitWithin(t, 5*time.Second, "owned provider stopped", func() bool { return strings.HasPrefix(p.w.processState(pid), "T") })
		scenario, next := p.writeScenario("new", []map[string]any{handStart(provider, probeNewSession), handCommand("ls")})
		r := p.launchIn(pane, home, next, nil, p.runtime[provider], p.w.executable, scenario, next)
		requireHandResults(t, r, 2)
		if r[0].Stdout != "" {
			t.Fatal(r)
		}
		requireSubset(t, handRow(t, r[1]), map[string]any{"session.unbound": true, "resume.session": probeOldSession})
		refused := p.w.rows(fmt.Sprintf("SELECT runtime_start_refusal AS observation FROM bindings WHERE runtime_pid=%d", pid))[0]["observation"].(string)
		requireSubset(t, jsonObject(t, refused), map[string]any{"reason": "previous_session_unknown"})
	}()
	waitWithin(t, 15*time.Second, "old provider report", func() bool { _, err := os.Stat(report); return err == nil })
	requireHandResults(t, readScenarioReport(t, report), 3)
}

func (p *providerScenario) handOther(provider, home string) {
	t := p.w.t
	pane := p.shell()
	run := func(driver string, steps ...map[string]any) []scenarioResult {
		scenario, report := p.writeScenario(driver, steps)
		r := p.launchIn(pane, home, report, nil, p.runtime[driver], p.w.executable, scenario, report)
		requireHandResults(t, r, len(steps))
		if p.exitStatus(strings.TrimSuffix(report, ".json")+".log") != "0" {
			t.Fatal(r)
		}
		return r
	}
	original := run(provider, handCommand("name", "Hand Reader", "-s"), handStart(provider, probeOldSession))
	other := "claude"
	if provider == "claude" {
		other = "codex"
	}
	next := run(other, handStart(other, probeNewSession), handCommand("ls"))
	if next[0].Stdout != "" {
		t.Fatal(next)
	}
	requireSubset(t, handRow(t, next[1]), map[string]any{"id": jsonObject(t, original[0].Stdout)["id"], "resume.session": probeOldSession, "session.unbound": true})
}

// A provider started by hand in the pane a finished provider left behind,
// whether `tmt run` launched it or it was started by hand and bound, is
// native Caller::Bound: the binding still names that pane and the previous
// process is gone, so the start is admitted with its own transition, a
// launch owner is dropped and the identity context is injected
// (provider_hook_command.rs observe_lifecycle_event, refused_start;
// drivers/claude.rs and drivers/codex.rs propose for a new incarnation).
func TestHandStartAfterFinishedRunMatchesNative(t *testing.T) {
	if flavor.Trial {
		t.Skip("provider hooks require the full CLI")
	}
	for _, provider := range []string{"claude", "codex"} {
		for _, source := range []string{"startup", "resume"} {
			for _, first := range []string{"run", "hand"} {
				t.Run(provider+"/"+source+"/"+first, func(t *testing.T) {
					t.Parallel()
					forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
						p := w.providerScenario()
						home, err := filepath.EvalSymlinks(t.TempDir())
						if err != nil {
							t.Fatal(err)
						}
						start := func(source, session string) map[string]any {
							if provider == "codex" {
								return codexStart(source, session, "gpt-5")
							}
							return claudeHookStep("SessionStart", source, session, "")
						}
						session := "SELECT runtime_state, last_transition, launch_owner_pid IS NULL AS ownerless, " +
							"observed_provider_session_id AS session, runtime_start_refusal AS refusal FROM bindings"
						pane := p.shell()
						want := []map[string]any{{"runtime_state": "ended", "last_transition": "ended", "ownerless": int64(0),
							"session": probeOldSession, "refusal": nil}}
						if first == "run" {
							scenario, report := p.writeScenario("launched", []map[string]any{start("startup", probeOldSession)})
							requireCleanResults(t, p.launchIn(pane, home, report, nil, w.executable, "run", "--no-channel", "--save",
								"Relaunch Reader", p.runtime[provider], w.executable, scenario, report), 1)
							if status := p.exitStatus(strings.TrimSuffix(report, ".json") + ".log"); status != "0" {
								t.Fatalf("launcher exit %s", status)
							}
						} else {
							// The bound provider exits with no end hook: its runtime is still the recorded one.
							scenario, report := p.writeScenario("first", []map[string]any{
								handCommand("name", "Relaunch Reader", "-s"), start("startup", probeOldSession)})
							requireHandResults(t, p.launchIn(pane, home, report, nil, p.runtime[provider], w.executable, scenario, report), 2)
							want[0]["runtime_state"], want[0]["last_transition"], want[0]["ownerless"] = "running", "started", int64(1)
						}
						p.waitRuntimeExit(provider)
						if got := w.rows(session); !reflect.DeepEqual(got, want) {
							t.Fatalf("finished first binding %v", got)
						}
						identity := w.rows("SELECT id FROM identities")[0]["id"].(string)

						scenario, report := p.writeScenario("hand", []map[string]any{start(source, probeNewSession)})
						hand := p.launchIn(pane, home, report, nil, p.runtime[provider], w.executable, scenario, report)
						requireCleanResults(t, hand, 1)
						context := hookContext(t, hand[0].Stdout)
						if !strings.Contains(context, `TMT identity: "Relaunch Reader" (saved)`) || !strings.Contains(context, identity) {
							t.Fatalf("hand start context %q", context)
						}
						transition := map[string]string{"startup": "started", "resume": "resumed"}[source]
						want = []map[string]any{{"runtime_state": "running", "last_transition": transition, "ownerless": int64(1),
							"session": probeNewSession, "refusal": nil}}
						if got := w.rows(session); !reflect.DeepEqual(got, want) {
							t.Fatalf("hand start binding %v", got)
						}
						if got := w.rows("SELECT remembered_harness, provider_session_id FROM identity_session_preferences"); !reflect.DeepEqual(got,
							[]map[string]any{{"remembered_harness": provider, "provider_session_id": probeNewSession}}) {
							t.Fatalf("remembered session %v", got)
						}
					})
				})
			}
		}
	}
}
