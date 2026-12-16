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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/invoke"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// Each case replays one typescript/test/e2e/hand-resume.e2e.test.ts scenario
// on the tmux host with a hand-started provider (fakehookcaller in the native
// claude-hook-fixture's shape: a parent named like the provider that runs CLI
// steps as its children and adds no provider variable). A case fails with its
// whole transcript, every step's stdout and stderr and the binding row, when
// the Go runtime misses the fact the TypeScript row asserts, or differs from
// native where native is available. Cases are enabled as their root lands:
// B-this (R1), R-resumed-first and C-pane-process (R2), D-stopped and
// E-other-driver (R3), A-adopt and R-foreign-preferred (R4).
const (
	probeOldSession = "11111111-1111-4111-8111-111111111111"
	probeNewSession = "22222222-2222-4222-8222-222222222222"
)

func TestHandResumeMatchesNative(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		scenarios := []string{"A-adopt", "B-this", "R-resumed-first", "R-foreign-preferred", "C-pane-process", "D-stopped", "E-other-driver"}
		if provider == "codex" {
			// B-this needs a Codex rollout database this fixture does not
			// make. TestHandResumeProcess covers tmux and Docker covers the external driver.
			scenarios = slices.DeleteFunc(scenarios, func(name string) bool { return name == "B-this" })
		}
		for _, scenario := range scenarios {
			t.Run(provider+"/"+scenario, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
				defer cancel()
				bin := t.TempDir()
				launcher := filepath.Join(bin, flavor.Binary)
				buildPrivateFixture(t, ctx, launcher, "../../cmd/tmt")
				fakes := map[string]string{}
				for _, name := range []string{"claude", "codex"} {
					dir := filepath.Join(bin, name+"-bin")
					if err := os.Mkdir(dir, 0700); err != nil {
						t.Fatal(err)
					}
					fakes[name] = filepath.Join(dir, name)
					buildPrivateFixture(t, ctx, fakes[name], "../../test/fixtures/fakehookcaller")
				}
				facts, transcript := handResumeCase(t, ctx, launcher, fakes, provider, scenario)
				want := map[string]string{
					"A-adopt": "first=observed:old,resume:old,unbound:false switched=resume:old,unbound:true adopted=resume:new,unbound:false" +
						" row=state:running,transition:resumed,observed:new,same-process:true,remembered:new,model-kept:true",
					"B-this": "bind=unbound:false listed=resume:new,unbound:false",
					// Native ClaudeObservation::propose (drivers/claude.rs:60-110)
					// and the Codex proposal (drivers/codex.rs:200-242): a
					// binding with no key admits the start with the event's own
					// transition, so a first SessionStart with source "resume"
					// is observed, running and resumed.
					// refused_start's first rule on a binding with no key
					// (provider_hook_command.rs:2089-2102): another preferred
					// driver refuses the start; no key, preference unchanged.
					"R-foreign-preferred": "observed:none refusal=driver_mismatch preferred:other",
					"R-resumed-first":     "first=observed:old,state:running,transition:resumed listed=resume:old,unbound:false",
					// refused_start (provider_hook_command.rs:2089-2112): the
					// pane's own process is never adopted, and the reason is recorded.
					"C-pane-process": "listed=resume:none,unbound:true refusal=pane_process",
					"D-stopped":      "first=observed:old listed=resume:old,unbound:true refusal=previous_session_unknown",
					"E-other-driver": "listed=resume:old,unbound:true refusal=driver_mismatch",
				}[scenario]
				nativeWant := want
				if scenario == "A-adopt" {
					// The verified main reports the successor before the old
					// End. Go learns it immediately. Rust waits for resume.
					transition := "resumed"
					if provider == "claude" {
						// Repeating an admitted Claude key keeps the first transition.
						transition = "started"
					}
					want = "first=observed:old,resume:old,unbound:false switched=resume:new,unbound:false adopted=resume:new,unbound:false" +
						" row=state:running,transition:" + transition + ",observed:new,same-process:true,remembered:new,model-kept:true"
				}
				// The facts of a passing case are the pair's evidence
				// (go/test/parity/pair-evidence.txt).
				t.Logf("Go %s/%s: %s", provider, scenario, facts)
				if facts != want {
					t.Errorf("Go %s/%s\n got: %s\nwant: %s\n%s", provider, scenario, facts, want, transcript)
				}
				if native := os.Getenv("TMT_GO_PARITY_NATIVE"); flavor.NativeCompatible && !flavor.Trial && native != "" {
					nativeFacts, nativeTranscript := handResumeCase(t, ctx, native, fakes, provider, scenario)
					t.Logf("native %s/%s: %s", provider, scenario, nativeFacts)
					if nativeFacts != nativeWant {
						t.Errorf("native %s/%s\n got: %s\nwant: %s\n  Go: %s\n%s", provider, scenario, nativeFacts, nativeWant, facts, nativeTranscript)
					}
				}
			})
		}
	}
}

func handResumeCase(t *testing.T, ctx context.Context, launcher string, fakes map[string]string, provider, scenario string) (string, string) {
	t.Helper()
	world := t.TempDir()
	root := storagetest.Seed(t, filepath.Join(world, "state"))
	server := tmuxtest.Start(t)
	env := clitest.RequireEnvironment(t, append(tmuxtest.GuardEnv(),
		"HOME="+world, flavor.EnvHome+"="+root.Dir, "PATH="+world+":"+clitest.ToolPath,
		"TMT_EXECUTABLE="+launcher, "TMT_HOOK_CALLER_BARE=1"))
	if err := invoke.CheckTmuxTestObservedSocket(server.Socket, env); err != nil {
		t.Fatal(err)
	}
	other := map[string]string{"claude": "codex", "codex": "claude"}[provider]
	first, second := filepath.Join(world, "first"), filepath.Join(world, "second")
	for _, dir := range []string{first, second} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	// $1 first provider, $2 its directory, $3 second provider, $4 its
	// directory, $5 exit file, $6 gate file.
	script := map[string]string{
		"A-adopt":             `TMT_HOOK_CALLER_DIR="$2" "$1"`,
		"B-this":              `TMT_HOOK_CALLER_DIR="$2" "$1"`,
		"R-resumed-first":     `TMT_HOOK_CALLER_DIR="$2" "$1"`,
		"R-foreign-preferred": `TMT_HOOK_CALLER_DIR="$2" "$1"`,
		"C-pane-process":      `while [ ! -e "$6" ]; do /bin/sleep 0.05; done; TMT_HOOK_CALLER_DIR="$2" exec "$1"`,
		"D-stopped":           `TMT_HOOK_CALLER_DIR="$2" "$1" & TMT_HOOK_CALLER_DIR="$4" "$3"; wait`,
		"E-other-driver":      `TMT_HOOK_CALLER_DIR="$2" "$1" && TMT_HOOK_CALLER_DIR="$4" "$3"`,
	}[scenario]
	secondFake := fakes[provider]
	if scenario == "E-other-driver" {
		secondFake = fakes[other]
	}
	host, err := newTmuxClient()
	if err != nil {
		t.Fatal(err)
	}
	exit, gate := filepath.Join(world, "caller-exit"), filepath.Join(world, "gate")
	pane, err := host.Launch(ctx, ports.LaunchSpec{Server: server.Socket, Session: "t", Window: "hand-resume", Dir: world,
		Command: ports.ProcessSpec{Path: "/bin/sh", Env: env, Args: []string{"-c", script + `
printf '%s\n' "$?" > "$5.tmp" && /bin/mv "$5.tmp" "$5"
IFS= read -r keep
`, "fixture", fakes[provider], first, secondFake, second, exit, gate}}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, dir := range []string{first, second} {
			publishFixtureFile(t, filepath.Join(dir, "stop"), nil)
		}
	})
	var transcript strings.Builder
	t.Cleanup(func() {
		if t.Failed() {
			screen, _ := host.Capture(context.Background(), pane, ports.CaptureOpts{})
			t.Logf("%s %s/%s so far:\n%s  pane: %s", filepath.Base(launcher), provider, scenario, transcript.String(), screen.Text)
		}
	})
	read := func(path string) string {
		t.Helper()
		var data []byte
		waitForPrivateFake(t, ctx, func() (bool, error) {
			var err error
			data, err = os.ReadFile(path)
			if os.IsNotExist(err) {
				return false, nil
			}
			return err == nil, err
		})
		return string(data)
	}
	counts := map[string]int{}
	// step runs a CLI command (args) or a hook (payload) as the provider's child.
	step := func(dir, payload string, args ...string) string {
		t.Helper()
		counts[dir]++
		stage := filepath.Join(dir, fmt.Sprintf("event-%d", counts[dir]))
		if len(args) != 0 {
			publishFixtureFile(t, stage+".cmd", []byte(strings.Join(args, "\n")+"\n"))
		}
		publishFixtureFile(t, stage, []byte(payload))
		read(stage + ".done")
		out, stderr := read(stage+".out"), read(stage+".err")
		label := strings.Join(args, " ")
		if label == "" {
			label = "__hook " + payload
		}
		fmt.Fprintf(&transcript, "  %s %s\n    stdout=%s\n    stderr=%s\n", filepath.Base(dir), label, strings.TrimSpace(out), strings.TrimSpace(stderr))
		return out
	}
	start := func(session, source string) string {
		return fmt.Sprintf(`{"hook_event_name":"SessionStart","session_id":%q,"source":%q}`, session, source)
	}
	label := func(session *string) string {
		switch {
		case session == nil:
			return "none"
		case *session == probeOldSession:
			return "old"
		case *session == probeNewSession:
			return "new"
		}
		return "other"
	}
	// listed is the TypeScript row(): the Hand Reader entry of `ls --json`.
	listed := func(raw string) string {
		var report struct {
			Identities []struct {
				Name    string
				Resume  *struct{ Session *string }
				Session struct{ Unbound *bool }
			}
		}
		if err := json.Unmarshal([]byte(raw), &report); err != nil {
			return "unparsed"
		}
		for _, item := range report.Identities {
			if item.Name != "Hand Reader" {
				continue
			}
			resume, unbound := "none", "null"
			if item.Resume != nil {
				resume = label(item.Resume.Session)
			}
			if item.Session.Unbound != nil {
				unbound = strconv.FormatBool(*item.Session.Unbound)
			}
			return "resume:" + resume + ",unbound:" + unbound
		}
		return "absent"
	}
	var rowState, rowTransition string
	row := func() (observed, refusal string, pid int) {
		t.Helper()
		db, err := sql.Open("sqlite", root.Database)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var state, transition, session, start sql.NullString
		var runtime sql.NullInt64
		err = db.QueryRowContext(ctx, `SELECT b.runtime_state, b.last_transition, b.observed_provider_session_id,
 b.runtime_start_refusal, b.runtime_pid FROM bindings b JOIN identities i ON i.id=b.identity_id WHERE i.name='Hand Reader'`).
			Scan(&state, &transition, &session, &start, &runtime)
		fmt.Fprintf(&transcript, "  binding state=%q transition=%q session=%q refusal=%q runtime=%d (%v)\n",
			state.String, transition.String, session.String, start.String, runtime.Int64, err)
		var recorded struct{ Reason string }
		_ = json.Unmarshal([]byte(start.String), &recorded)
		var id *string
		if session.Valid {
			id = &session.String
		}
		rowState, rowTransition = state.String, transition.String
		return label(id), recorded.Reason, int(runtime.Int64)
	}
	ls := func(dir string) string { return listed(step(dir, "", "ls", "--json")) }

	var facts string
	var continued bool
	switch scenario {
	case "A-adopt":
		step(first, "", "name", "Hand Reader", "-s", "--json")
		// The first start reports a model, which the adoption must keep.
		step(first, fmt.Sprintf(`{"hook_event_name":"SessionStart","session_id":%q,"source":"startup","model":"fixture-model"}`, probeOldSession))
		observed, _, firstPID := row()
		facts = "first=observed:" + observed + "," + ls(first)
		step(first, start(probeNewSession, "startup"))
		facts += " switched=" + ls(first)
		step(first, fmt.Sprintf(`{"hook_event_name":"SessionEnd","session_id":%q,"reason":"other"}`, probeOldSession))
		step(first, start(probeNewSession, "resume"))
		facts += " adopted=" + ls(first)
		// The adopted row itself: running and resumed, the successor on the
		// same process, and the remembered state still holding the model.
		adopted, _, adoptedPID := row()
		db, err := sql.Open("sqlite", root.Database)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		var remembered, driverState sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT p.provider_session_id, p.driver_state FROM identity_session_preferences p
 JOIN identities i ON i.id=p.identity_id WHERE i.name='Hand Reader'`).Scan(&remembered, &driverState); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&transcript, "  preferences session=%q driver_state=%q\n", remembered.String, driverState.String)
		facts += fmt.Sprintf(" row=state:%s,transition:%s,observed:%s,same-process:%t,remembered:%s,model-kept:%t",
			rowState, rowTransition, adopted, firstPID > 1 && firstPID == adoptedPID, label(&remembered.String),
			strings.Contains(driverState.String, `"fixture-model"`))
	case "B-this":
		// The TypeScript peer names its session and its provider parent.
		pid := strings.TrimSpace(read(filepath.Join(first, "ready")))
		counts[first]++
		stage := filepath.Join(first, fmt.Sprintf("event-%d", counts[first]))
		variables := "CLAUDE_CODE_SESSION_ID=" + probeNewSession + "\nCLAUDE_PID=" + pid + "\n"
		if provider == "codex" {
			variables = "CODEX_THREAD_ID=" + probeNewSession + "\n"
		}
		publishFixtureFile(t, stage+".env", []byte(variables))
		publishFixtureFile(t, stage+".cmd", []byte("this\nHand Reader\n--json\n"))
		publishFixtureFile(t, stage, nil)
		read(stage + ".done")
		out, stderr := read(stage+".out"), read(stage+".err")
		fmt.Fprintf(&transcript, "  first this Hand Reader --json (%s)\n    stdout=%s\n    stderr=%s\n",
			strings.ReplaceAll(strings.TrimSpace(variables), "\n", " "), strings.TrimSpace(out), strings.TrimSpace(stderr))
		var bound struct{ Session struct{ Unbound *bool } }
		_ = json.Unmarshal([]byte(out), &bound)
		unbound := "null"
		if bound.Session.Unbound != nil {
			unbound = strconv.FormatBool(*bound.Session.Unbound)
		}
		facts = "bind=unbound:" + unbound + " listed=" + ls(first)
		row()
	case "C-pane-process":
		// The pane process itself becomes the provider after an outside add.
		serverPID := strings.TrimSpace(server.Run("display-message", "-p", "-t", pane.PaneID, "#{pid}"))
		paneEnv := invoke.OverlayEnv(env, []string{"TMUX=" + server.Socket + "," + serverPID + ",0", "TMUX_PANE=" + pane.PaneID})
		result, err := clitest.RunSpec(ctx, ports.ProcessSpec{Path: launcher, Env: paneEnv, Dir: world,
			Args: []string{"add", pane.PaneID, "Hand Reader", "-s", "--json"}, Timeout: 5 * time.Second, MaxOut: 8192})
		fmt.Fprintf(&transcript, "  outside add %s Hand Reader -s --json\n    stdout=%s\n    stderr=%s (%v)\n",
			pane.PaneID, strings.TrimSpace(string(result.Stdout)), strings.TrimSpace(string(result.Stderr)), err)
		publishFixtureFile(t, gate, nil)
		step(first, start(probeNewSession, "resume"))
		facts = "listed=" + ls(first)
		_, refusal, _ := row()
		facts += " refusal=" + refusal
	case "R-resumed-first":
		step(first, "", "name", "Hand Reader", "-s", "--json")
		step(first, start(probeOldSession, "resume"))
		observed, _, _ := row()
		facts = "first=observed:" + observed + ",state:" + rowState + ",transition:" + rowTransition + " listed=" + ls(first)
	case "R-foreign-preferred":
		step(first, "", "name", "Hand Reader", "-s", "--json")
		// Seeded in the private store: the identity prefers the other provider.
		db, err := sql.Open("sqlite", root.Database)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.ExecContext(ctx, `INSERT INTO identity_session_preferences(identity_id, preferred_harness)
 SELECT id, ? FROM identities WHERE name='Hand Reader'
 ON CONFLICT(identity_id) DO UPDATE SET preferred_harness=excluded.preferred_harness`, other); err != nil {
			t.Fatal(err)
		}
		step(first, start(probeOldSession, "resume"))
		observed, refusal, _ := row()
		var preferred sql.NullString
		if err := db.QueryRowContext(ctx, `SELECT p.preferred_harness FROM identity_session_preferences p
 JOIN identities i ON i.id=p.identity_id WHERE i.name='Hand Reader'`).Scan(&preferred); err != nil {
			t.Fatal(err)
		}
		kept := preferred.String
		if kept == other {
			kept = "other"
		}
		facts = "observed:" + observed + " refusal=" + refusal + " preferred:" + kept
	case "D-stopped":
		step(first, "", "name", "Hand Reader", "-s", "--json")
		step(first, start(probeOldSession, "resume"))
		observed, _, pid := row()
		facts = "first=observed:" + observed
		if pid > 1 {
			// Stopped and continued from the test's own private tmux server.
			server.Run("run-shell", "/bin/kill -STOP "+strconv.Itoa(pid))
			// Continued below; the cleanup only covers a failure before that,
			// since the process has exited by the end of a completed case.
			t.Cleanup(func() {
				if !continued {
					server.Run("run-shell", "/bin/kill -CONT "+strconv.Itoa(pid))
				}
			})
			waitForPrivateFake(t, ctx, func() (bool, error) {
				observed, err := (runtime.Observer{Process: process.Runner{}}).Observe(ctx, pid)
				return err == nil && observed.State == runtime.Suspended, nil
			})
		}
		step(second, start(probeNewSession, "resume"))
		facts += " listed=" + ls(second)
		_, refusal, _ := row()
		facts += " refusal=" + refusal
		if pid > 1 {
			server.Run("run-shell", "/bin/kill -CONT "+strconv.Itoa(pid))
			continued = true
		}
	case "E-other-driver":
		step(first, "", "name", "Hand Reader", "-s", "--json")
		step(first, start(probeOldSession, "resume"))
		row()
		publishFixtureFile(t, filepath.Join(first, "stop"), nil)
		step(second, start(probeNewSession, "resume"))
		facts = "listed=" + ls(second)
		_, refusal, _ := row()
		facts += " refusal=" + refusal
	}
	for _, dir := range []string{first, second} {
		publishFixtureFile(t, filepath.Join(dir, "stop"), nil)
	}
	if scenario != "C-pane-process" {
		// The exec'd provider is the pane process: nothing writes its exit.
		waitPrivateLaunchSettled(t, exit, root)
	}
	return facts, filepath.Base(launcher) + " " + provider + "/" + scenario + ":\n" + transcript.String()
}
