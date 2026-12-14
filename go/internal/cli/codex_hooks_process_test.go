package cli

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

const (
	codexHookSession = "33333333-3333-4333-8333-333333333333"
	codexHookForeign = "44444444-4444-4444-8444-444444444444"
)

// codexStart is a Codex SessionStart; Codex documents `model` on every hook input.
func codexStart(source, id, model string) map[string]any {
	return map[string]any{"args": []string{"__hook", "codex"},
		"input": map[string]any{"hook_event_name": "SessionStart", "source": source, "session_id": id, "model": model}}
}

// Ported: maps independent Codex then shared exact-thread hooks without
// using the server pane.
func TestCodexHooksProcessIndependentThenShared(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		scenario := w.providerScenario()
		owner := scenario.owner()
		owner.jsonCommand("name", "Owner", "-s")
		owner.jsonCommand("config", "set", "ui.paneBadge", "on", "--global")
		home := filepath.Join(w.sandbox, "codex home")
		if err := os.Mkdir(home, 0700); err != nil {
			t.Fatal(err)
		}
		idle := "Codex Reader (tmt)"
		running := "#[push-default]#[fg=green]●#[default]#[pop-default] " + idle
		codex := scenario.runtime["codex"]
		// Retain a real shell for the later exact shared resume and client exit.
		target := scenario.shell()
		badges := map[int]string{}
		steps := []map[string]any{
			{"args": []string{"name", "Codex Reader", "-s", "--json"}},
			codexStart("startup", codexHookSession, "gpt-5.2-codex"),
			codexStart("compact", codexHookSession, "gpt-5.2-codex"),
			{"args": []string{"whoami", "--json"}},
			{"args": []string{"__hook", "codex"}, "input": map[string]any{"hook_event_name": "SessionEnd", "reason": "other", "session_id": codexHookSession}},
		}
		checkpoints := map[string]func(){}
		for _, after := range []int{0, 1} {
			path := filepath.Join(w.sandbox, fmt.Sprintf("badge-%d", after))
			steps[after+1]["checkpoint"] = path
			checkpoints[path] = func() { badges[after] = scenario.badgeOf(target) }
		}
		independent, report := scenario.writeScenario("codex-independent", steps)
		independentSent := time.Now().UnixMilli()
		results := scenario.launchIn(target, home, report, checkpoints, codex, w.executable, independent, report)
		requireCleanResults(t, results, 5)
		identity := jsonObject(t, results[0].Stdout)["id"].(string)
		if badges[0] != idle || badges[1] != running || scenario.badgeOf(target) != idle {
			t.Fatalf("independent badges %v, after end %q", badges, scenario.badgeOf(target))
		}
		for _, index := range []int{1, 2} {
			if !strings.Contains(hookContext(t, results[index].Stdout), identity) {
				t.Fatalf("start %d: %+v", index, results[index])
			}
		}
		requireSubset(t, jsonObject(t, results[3].Stdout), map[string]any{"id": identity, "sessionState": "running"})
		where := " WHERE b.identity_id = " + sqlText(identity)
		read := func() map[string]any {
			rows := w.rows("SELECT b.pane_id, b.observed_provider_session_id, b.runtime_state, p.runtime_mode FROM bindings b " +
				"JOIN identity_session_preferences p ON b.identity_id = p.identity_id" + where)
			if len(rows) != 1 {
				t.Fatalf("binding rows %v", rows)
			}
			return rows[0]
		}
		preferences := func() []map[string]any {
			return w.rows("SELECT * FROM identity_session_preferences WHERE identity_id = " + sqlText(identity))
		}
		// An admitted start that reports a model records it as the last observed
		// model too (driver state v5), at the start's own time.
		observedState := func(model string, since int64) float64 {
			t.Helper()
			rows := w.rows("SELECT driver_state_version, driver_state FROM identity_session_preferences WHERE identity_id = " + sqlText(identity))
			if len(rows) != 1 || rows[0]["driver_state_version"] != int64(5) {
				t.Fatalf("driver state %v", rows)
			}
			var doc struct {
				Model    string         `json:"model"`
				Observed map[string]any `json:"observed"`
			}
			raw := rows[0]["driver_state"].(string)
			if err := json.Unmarshal([]byte(raw), &doc); err != nil || len(jsonObject(t, raw)) != 2 || doc.Model != model ||
				len(doc.Observed) != 2 || doc.Observed["model"] != model {
				t.Fatalf("driver state %s, want model %s", raw, model)
			}
			at := doc.Observed["observedAtMs"].(float64)
			if int64(at) < since || int64(at) > time.Now().UnixMilli() {
				t.Fatalf("observed at %v, since %d", at, since)
			}
			return at
		}
		independentObserved := observedState("gpt-5.2-codex", independentSent)
		before := read()
		requireSubset(t, before, map[string]any{"runtime_state": "unknown", "runtime_mode": "embedded", "observed_provider_session_id": codexHookSession})
		with := func(state, mode string) map[string]any {
			want := maps.Clone(before)
			want["runtime_state"], want["runtime_mode"] = state, mode
			return want
		}
		// The old process must be gone, not merely done writing its report.
		if status := scenario.exitStatus(strings.TrimSuffix(report, ".json") + ".log"); status != "0" {
			t.Fatalf("independent runtime exit %s", status)
		}

		server := scenario.shell()
		refused := filepath.Join(w.sandbox, "codex-shared-refused")
		held := codexStart("resume", codexHookSession, "gpt-5.3-codex")
		held["checkpoint"] = refused
		shared, sharedReport := scenario.writeScenario("codex-shared", []map[string]any{
			// A refused start with its own model, checked before any valid start
			// could overwrite a wrong write.
			codexStart("resume", codexHookForeign, "gpt-foreign-codex"), held,
			codexStart("compact", codexHookSession, "gpt-5.3-codex"),
		})
		beforeRefused := map[string]any{"binding": read(), "preferences": preferences()}
		sharedSent := time.Now().UnixMilli()
		sharedResults := scenario.launchIn(server, home, sharedReport, map[string]func(){refused: func() {
			// The refused start changed no binding, preference or driver state:
			// the observation keeps its model and time from the independent start.
			if now := (map[string]any{"binding": read(), "preferences": preferences()}); !reflect.DeepEqual(now, beforeRefused) {
				t.Fatalf("refused start wrote %v, was %v", now, beforeRefused)
			}
			if at := observedState("gpt-5.2-codex", independentSent); at != independentObserved {
				t.Fatalf("refused start observed at %v", at)
			}
			if badge := scenario.badgeOf(server); badge != "" {
				t.Fatalf("server pane badge %q", badge)
			}
		}}, codex, "app-server", w.executable, shared, sharedReport)
		if len(sharedResults) != 3 || *sharedResults[0].Code != 0 || sharedResults[0].Stdout != "" || sharedResults[0].Stderr != "" {
			t.Fatalf("shared %+v", sharedResults)
		}
		for _, result := range sharedResults[1:] {
			if *result.Code != 0 || result.Stderr != "" || !strings.Contains(hookContext(t, result.Stdout), identity) {
				t.Fatalf("shared start %+v", result)
			}
		}
		if got := read(); !reflect.DeepEqual(got, with("running", "shared")) {
			t.Fatalf("shared binding %v", got)
		}
		// A reported model replaces the stored one and the last observation.
		if at := observedState("gpt-5.3-codex", sharedSent); at < independentObserved {
			t.Fatalf("shared observation %v before %v", at, independentObserved)
		}
		if badge := scenario.badgeOf(target); badge != running {
			t.Fatalf("target badge %q", badge)
		}
		if status := scenario.exitStatus(strings.TrimSuffix(sharedReport, ".json") + ".log"); status != "0" {
			t.Fatalf("shared runtime exit %s", status)
		}

		// An exact shared resume in the retained target shell runs this client.
		bin := filepath.Join(w.sandbox, "client-bin")
		resumed := filepath.Join(w.sandbox, "resumed-client")
		release := filepath.Join(w.sandbox, "release-client")
		writeFixture(t, filepath.Join(bin, "codex"), "#!/bin/sh\nfor a; do printf '%s\\0' \"$a\"; done > "+shellWord(resumed+".tmp")+
			" && mv "+shellWord(resumed+".tmp")+" "+shellWord(resumed)+"\nwhile [ ! -e "+shellWord(release)+" ]; do sleep 0.02; done\n")
		if err := os.Chmod(filepath.Join(bin, "codex"), 0700); err != nil {
			t.Fatal(err)
		}
		env := scenario.paneEnv(home)
		env["PATH"] = bin + string(os.PathListSeparator) + env["PATH"]
		clientLog := filepath.Join(w.sandbox, "client.log")
		// This hook-only fixture exercises plain exact resume, not app-server attachment.
		scenario.typeCommand(target, env, clientLog, w.executable, "run", "--resume", "--no-channel", "Codex Reader")
		var argv []string
		deadline := time.Now().Add(5 * time.Second)
		for {
			if data, err := os.ReadFile(resumed); err == nil && read()["runtime_state"] == "running" {
				argv = strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00")
				break
			}
			if time.Now().After(deadline) {
				log, _ := os.ReadFile(clientLog)
				t.Fatalf("owned exact shared resume not admitted: %v\n%s", read(), log)
			}
			time.Sleep(20 * time.Millisecond)
		}
		// Resume replays the exact session with the model its hooks reported.
		// Native still grants its state root to the Codex sandbox; Go stopped
		// requesting filesystem access in #7527 (contracts/driver-protocol-v1.md).
		if w.executable == os.Getenv("TMT_GO_PARITY_NATIVE") && len(argv) > 3 && reflect.DeepEqual(argv[1:3], []string{"--add-dir", w.root}) {
			argv = append(argv[:1:1], argv[3:]...)
		}
		if len(argv) != 7 || argv[0] != "resume" || argv[1] != "-c" || !strings.Contains(argv[2], " __digest-hook codex --discover-launch") ||
			!reflect.DeepEqual(argv[3:], []string{"-m", "gpt-5.3-codex", codexHookSession, "--no-daemon"}) {
			t.Fatalf("resume argv %q", argv)
		}
		if got := read(); !reflect.DeepEqual(got, with("running", "shared")) {
			t.Fatalf("resumed binding %v", got)
		}
		writeFixture(t, release, "exit")
		if status := scenario.exitStatus(clientLog); status != "0" {
			t.Fatalf("shared client exit %s", status)
		}
		if got := read(); !reflect.DeepEqual(got, with("unknown", "shared")) {
			t.Fatalf("after client exit %v", got)
		}
		if badge := scenario.badgeOf(target); badge != idle {
			t.Fatalf("target badge after exit %q", badge)
		}
	})
}

// tracedCaller is caller with a tmux on PATH that records each transport
// command before running the real tmux, as the e2e transportTrace wrapper does.
func tracedCaller(t *testing.T, caller *cliProcessWorld) (*cliProcessWorld, func() string) {
	t.Helper()
	real, ok := invoke.FindExecutable("tmux", caller.env["PATH"])
	if !ok {
		t.Fatal("no tmux on PATH")
	}
	dir := filepath.Join(t.TempDir(), "traced")
	trace := filepath.Join(dir, "trace.log")
	// Only transport commands are recorded, as in the e2e wrapper; reads that
	// identify the caller's own pane are not delivery.
	script := `#!/bin/sh
skip=
for word; do
	if [ -n "$skip" ]; then skip=; continue; fi
	case "$word" in
		-S|-L|-f) skip=1 ;;
		-*) ;;
		set-buffer|paste-buffer|send-keys) printf '%s\n' "$*" >> ` + shellWord(trace) + `; break ;;
		*) break ;;
	esac
done
exec ` + shellWord(real) + ` "$@"
`
	writeFixture(t, filepath.Join(dir, "tmux"), script)
	if err := os.Chmod(filepath.Join(dir, "tmux"), 0700); err != nil {
		t.Fatal(err)
	}
	traced := *caller
	traced.env = maps.Clone(caller.env)
	traced.env["PATH"] = dir + string(os.PathListSeparator) + caller.env["PATH"]
	return &traced, func() string { data, _ := os.ReadFile(trace); return string(data) }
}

// tool runs a system tool through clitest with the world's private roots,
// which clitest requires in every child environment.
func (w *cliProcessWorld) tool(path string, args ...string) ports.Bounded {
	w.t.Helper()
	env := make([]string, 0, len(w.env))
	for _, key := range slices.Sorted(maps.Keys(w.env)) {
		env = append(env, key+"="+w.env[key])
	}
	result, err := clitest.RunSpec(w.ctx, ports.ProcessSpec{Path: path, Args: args, Env: env, Timeout: 5 * time.Second, MaxOut: 1 << 16})
	if err != nil {
		w.t.Fatal(err)
	}
	return result
}

// processAlive reports whether pid still exists, through ps.
func (w *cliProcessWorld) processAlive(pid int64) bool {
	w.t.Helper()
	return w.tool("/bin/ps", "-p", strconv.FormatInt(pid, 10)).ExitCode == 0
}

// processState is ps's stat field for pid.
func (w *cliProcessWorld) processState(pid int64) string {
	w.t.Helper()
	return strings.TrimSpace(string(w.tool("/bin/ps", "-p", strconv.FormatInt(pid, 10), "-o", "stat=").Stdout))
}

// signal sends a named signal to pid through kill(1).
func (w *cliProcessWorld) signal(pid int64, name string) {
	w.t.Helper()
	if result := w.tool("/bin/kill", "-"+name, strconv.FormatInt(pid, 10)); result.ExitCode != 0 {
		w.t.Fatalf("kill -%s %d: %+v", name, pid, result)
	}
}

// Ported: <driver> <reason> session end permits same-process turnover.
func TestCodexHooksProcessSessionEndTurnover(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ driver, reason string }{
		{"codex", "other"}, {"claude", "logout"}, {"claude", "prompt_input_exit"}, {"claude", "other"},
	} {
		t.Run(c.driver+"-"+c.reason, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				scenario := w.providerScenario()
				sender, trace := tracedCaller(t, scenario.owner())
				sender.jsonCommand("name", "Turnover sender", "-s")
				home := filepath.Join(w.sandbox, "turnover home")
				if err := os.Mkdir(home, 0700); err != nil {
					t.Fatal(err)
				}
				event := func(name, id, transition string) map[string]any {
					input := map[string]any{"hook_event_name": name, "session_id": id}
					if name == "SessionStart" {
						input["source"] = transition
					} else {
						input["reason"] = transition
					}
					return map[string]any{"args": []string{"__hook", c.driver}, "input": input}
				}
				pane := scenario.shell()
				where := "SELECT * FROM bindings WHERE pane_id = " + sqlText(pane)
				binding := func() map[string]any {
					rows := w.rows(where)
					if len(rows) != 1 {
						t.Fatalf("bindings %v", rows)
					}
					return rows[0]
				}
				checkpoint := filepath.Join(w.sandbox, "turnover-checkpoint")
				restart := event("SessionStart", codexHookForeign, "startup")
				restart["checkpoint"] = checkpoint
				steps, report := scenario.writeScenario("turnover", []map[string]any{
					{"args": []string{"name", "Turnover recipient", "-s", "--json"}},
					event("SessionStart", codexHookSession, "startup"),
					event("SessionEnd", codexHookSession, c.reason),
					restart,
					// A delayed end for the old session cannot undo the new start.
					event("SessionEnd", codexHookSession, c.reason),
					{"args": []string{"whoami", "--json"}},
				})
				var ended map[string]any
				results := scenario.launchIn(pane, home, report, map[string]func(){checkpoint: func() {
					ended = binding()
					requireSubset(t, ended, map[string]any{"runtime_state": "unknown", "last_transition": "ended", "observed_provider_session_id": codexHookSession})
					if !w.processAlive(ended["runtime_pid"].(int64)) {
						t.Fatalf("ended runtime %v is gone", ended["runtime_pid"])
					}
				}}, scenario.runtime[c.driver], w.executable, steps, report, "--listen")
				identity := ended["identity_id"].(string)
				if results[3].Stderr != "" || !strings.Contains(hookContext(t, results[3].Stdout), identity) {
					t.Fatalf("new start %+v", results[3])
				}
				if !strings.Contains(results[4].Stderr, "continuing without context") {
					t.Fatalf("delayed end %+v", results[4])
				}
				requireSubset(t, jsonObject(t, results[5].Stdout), map[string]any{"id": identity, "sessionState": "running"})
				requireSubset(t, binding(), map[string]any{"runtime_pid": ended["runtime_pid"], "runtime_start_identity": ended["runtime_start_identity"],
					"runtime_state": "running", "observed_provider_session_id": codexHookForeign})
				sent := sender.jsonCommand("talk", "Turnover recipient", "turnover delivered once", "--detach", "--force")
				requireSubset(t, sent, map[string]any{"status": "sent", "pane": pane})
				if _, has := sent["offline"]; has {
					t.Fatalf("talk %v", sent)
				}
				received := strings.TrimSuffix(report, ".json") + ".input.json"
				deadline := time.Now().Add(5 * time.Second)
				var input []string
				for {
					if data, err := os.ReadFile(received); err == nil {
						if err := json.Unmarshal(data, &input); err != nil {
							t.Fatal(err)
						}
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("no runtime-produced request input")
					}
					time.Sleep(20 * time.Millisecond)
				}
				request := sent["requestId"].(string)
				replies := 0
				for _, line := range input {
					if strings.HasPrefix(line, filepath.Base(w.executable)+" reply "+request+" ") {
						replies++
					}
				}
				if !slices.Contains(input, "turnover delivered once") || replies != 1 {
					t.Fatalf("delivered input %q", input)
				}
				if got := w.rows("SELECT wake_state FROM request_attempts WHERE request_id = " + sqlText(request)); !reflect.DeepEqual(got, []map[string]any{{"wake_state": "sent"}}) {
					t.Fatalf("attempts %v", got)
				}
				if status := scenario.exitStatus(strings.TrimSuffix(report, ".json") + ".log"); status != "0" {
					t.Fatalf("runtime exit %s", status)
				}
				before := trace()
				// The delivered talk went through the traced transport, so an
				// unchanged trace below means no delivery was attempted.
				if !strings.Contains(before, "send-keys") && !strings.Contains(before, "paste-buffer") {
					t.Fatalf("delivered talk left no transport trace: %q", before)
				}
				offline := sender.jsonCommand("talk", "Turnover recipient", "after process exit", "--detach", "--force")
				requireSubset(t, offline, map[string]any{"status": "queued", "offline": true, "notification": "not_attempted", "waitingFor": "recipient_inbox_pull"})
				if after := trace(); after != before {
					t.Fatalf("offline talk reached tmux:\nbefore %q\nafter %q", before, after)
				}
			})
		})
	}
}

// Ported: plain talk reaches an idle Codex after SessionEnd without another
// start (legacy=false|true).
func TestCodexHooksProcessIdleTalkAfterSessionEnd(t *testing.T) {
	t.Parallel()
	for _, legacy := range []bool{false, true} {
		t.Run(map[bool]string{false: "current", true: "legacy-ended-state"}[legacy], func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				scenario := w.providerScenario()
				sender, trace := tracedCaller(t, scenario.owner())
				sender.jsonCommand("name", "Idle sender", "-s")
				home := filepath.Join(w.sandbox, "idle home")
				if err := os.Mkdir(home, 0700); err != nil {
					t.Fatal(err)
				}
				program := filepath.Base(w.executable)
				checkpoint := filepath.Join(w.sandbox, "idle-checkpoint")
				steps, report := scenario.writeScenario("idle", []map[string]any{
					codexStart("startup", codexHookSession, "gpt-5.2-codex"),
					{"args": []string{"__hook", "codex"}, "input": map[string]any{"hook_event_name": "SessionEnd", "session_id": codexHookSession, "reason": "other"}},
					// This gate changes no provider state. No SessionStart or user input follows End.
					{"args": []string{"whoami", "--json"}, "checkpoint": checkpoint},
				})
				pane := scenario.shell()
				binding := func() map[string]any {
					rows := w.rows("SELECT * FROM bindings WHERE pane_id = " + sqlText(pane))
					if len(rows) != 1 {
						t.Fatalf("bindings %v", rows)
					}
					return rows[0]
				}
				var runtime int64
				t.Cleanup(func() {
					if runtime != 0 && w.processAlive(runtime) {
						w.signal(runtime, "CONT")
					}
				})
				var request string
				results := scenario.launchIn(pane, home, report, map[string]func(){checkpoint: func() {
					ended := binding()
					runtime = ended["runtime_pid"].(int64)
					requireSubset(t, ended, map[string]any{"runtime_state": "unknown", "last_transition": "ended", "observed_provider_session_id": codexHookSession})
					owner, _ := ended["launch_owner_pid"].(int64)
					if owner <= 0 || ended["launch_owner_start_identity"] == nil || ended["launch_owner_start_identity"] == "" ||
						!w.processAlive(runtime) || !w.processAlive(owner) {
						t.Fatalf("ended binding %v", ended)
					}
					if legacy {
						w.mutate("UPDATE bindings SET runtime_state = 'ended' WHERE pane_id = " + sqlText(pane))
					}
					recorded := binding()

					// Exact PID alone is insufficient: a stopped recipient cannot accept input.
					w.signal(runtime, "STOP")
					deadline := time.Now().Add(5 * time.Second)
					for !strings.HasPrefix(w.processState(runtime), "T") {
						if time.Now().After(deadline) {
							t.Fatalf("runtime state %q", w.processState(runtime))
						}
						time.Sleep(20 * time.Millisecond)
					}
					refused := sender.run("talk", "Idle recipient", "stopped JSON refusal", "--detach", "--force", "--json")
					doc := jsonObject(t, string(refused.Stdout))
					message, _ := field(doc, "error.message").(string)
					suggestion, _ := field(doc, "error.suggestion").(string)
					if refused.ExitCode != 1 || doc["deliveryState"] != "not_delivered" || field(doc, "error.code") != "DELIVERY_PREPARATION_FAILED" ||
						!strings.Contains(message, "not delivered live") || !strings.Contains(suggestion, program+" inbox --identity 'Idle recipient' --json") {
						t.Fatalf("stopped JSON talk %+v %s", refused, refused.Stdout)
					}
					human := sender.run("talk", "Idle recipient", "stopped human refusal", "--detach", "--force")
					stderr := string(human.Stderr)
					if human.ExitCode != 1 || !strings.Contains(stderr, "not delivered live") ||
						!strings.Contains(stderr, "In the recipient's pane, start a new turn or session") ||
						!strings.Contains(stderr, program+" resume 'Idle recipient' there") {
						t.Fatalf("stopped human talk %+v", human)
					}
					if got := trace(); got != "" {
						t.Fatalf("refused talks reached the transport:\n%s", got)
					}
					w.signal(runtime, "CONT")

					sent := sender.jsonCommand("talk", "Idle recipient", "idle delivery without typing", "--detach", "--force")
					requireSubset(t, sent, map[string]any{"status": "sent", "pane": pane})
					if _, has := sent["offline"]; has {
						t.Fatalf("talk %v", sent)
					}
					request = sent["requestId"].(string)
					// Delivery verified the runtime again without repairing the
					// provider observation.
					now := binding()
					before, _ := time.Parse(time.RFC3339Nano, recorded["last_verified_at"].(string))
					after, err := time.Parse(time.RFC3339Nano, now["last_verified_at"].(string))
					if err != nil || after.Before(before) {
						t.Fatalf("last verified %v then %v", recorded["last_verified_at"], now["last_verified_at"])
					}
					delete(recorded, "last_verified_at")
					delete(now, "last_verified_at")
					if !reflect.DeepEqual(now, recorded) {
						t.Fatalf("binding changed:\n%v\n%v", now, recorded)
					}
					if got := w.rows("SELECT wake_state FROM request_attempts WHERE request_id = " + sqlText(request)); !reflect.DeepEqual(got, []map[string]any{{"wake_state": "sent"}}) {
						t.Fatalf("attempts %v", got)
					}
				}}, w.executable, "run", "--no-channel", "-s", "Idle recipient", scenario.runtime["codex"], w.executable, steps, report, "--listen")
				received := strings.TrimSuffix(report, ".json") + ".input.json"
				deadline := time.Now().Add(5 * time.Second)
				var input []string
				for {
					if data, err := os.ReadFile(received); err == nil {
						if err := json.Unmarshal(data, &input); err != nil {
							t.Fatal(err)
						}
						break
					}
					if time.Now().After(deadline) {
						t.Fatal("idle runtime consumed no talk")
					}
					time.Sleep(20 * time.Millisecond)
				}
				delivered, replies := 0, 0
				for _, line := range input {
					if line == "idle delivery without typing" {
						delivered++
					}
					if strings.HasPrefix(line, program+" reply "+request+" ") {
						replies++
					}
				}
				if delivered != 1 || replies != 1 {
					t.Fatalf("input %q", input)
				}
				// whoami reports fresh runtime readiness; the SQL assertions above
				// separately prove that the provider observation was not repaired.
				if len(results) != 3 || jsonObject(t, results[2].Stdout)["sessionState"] != "running" {
					t.Fatalf("results %+v", results)
				}
				if status := scenario.exitStatus(strings.TrimSuffix(report, ".json") + ".log"); status != "0" {
					t.Fatalf("run exit %s", status)
				}
			})
		})
	}
}

// Ported: requires the hook runtime to exit and be reaped after publishing
// its report. A published report is not an exit: the listening runtime stays
// until its delivery ends, and only then does its shell record the status.
func TestCodexHooksProcessRuntimeReapedAfterReport(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		scenario := w.providerScenario()
		home := filepath.Join(w.sandbox, "held home")
		if err := os.Mkdir(home, 0700); err != nil {
			t.Fatal(err)
		}
		steps, report := scenario.writeScenario("held-runtime", []map[string]any{
			{"args": []string{"name", "Held Reader", "-s", "--json"}}, codexStart("startup", codexHookSession, "gpt-5.2-codex"),
		})
		pane := scenario.shell()
		results := scenario.launchIn(pane, home, report, nil, scenario.runtime["codex"], w.executable, steps, report, "--listen")
		requireCleanResults(t, results, 2)
		identity := jsonObject(t, results[0].Stdout)["id"].(string)
		if !strings.Contains(hookContext(t, results[1].Stdout), identity) {
			t.Fatalf("start %+v", results[1])
		}
		rows := w.rows("SELECT runtime_pid FROM bindings WHERE identity_id = " + sqlText(identity))
		if len(rows) != 1 || !w.processAlive(rows[0]["runtime_pid"].(int64)) {
			t.Fatalf("runtime %v", rows)
		}
		log := strings.TrimSuffix(report, ".json") + ".log"
		time.Sleep(100 * time.Millisecond) // the e2e helper's 100 ms negative window
		if data, _ := os.ReadFile(log); strings.Contains(string(data), "exit ") {
			t.Fatalf("held runtime exited after its report: %s", data)
		}
		scenario.server.Run("send-keys", "-t", pane, "-l", "Submit your response with the command above.")
		scenario.server.Run("send-keys", "-t", pane, "Enter")
		if status := scenario.exitStatus(log); status != "0" {
			t.Fatalf("runtime exit %s", status)
		}
	})
}
