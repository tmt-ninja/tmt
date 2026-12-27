package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/tmux"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// providerScenario runs the e2e image's provider runtime,
// go/test/fixtures/claude-hook-fixture, installed as `claude`, `codex` or `agy`, in
// a private tmux pane: each scenario step runs the arm's CLI from inside that
// provider process and the fixture stages one {code, badge, stdout, stderr}
// report, as typescript/test/e2e does with /opt/tmt-tests/claude and
// /opt/tmt-tests/hook-runtime/codex. Hook admission finds the provider by
// that process name in the caller's ancestry.
type providerScenario struct {
	w       *cliProcessWorld
	server  *tmuxtest.Server
	runtime map[string]string
	// pane is the last run's provider pane.
	pane string
	// mayMiss is the one checkpoint that a run may end without.
	mayMiss string
}

type scenarioResult struct {
	Code *int `json:"code"`
	// ElapsedMs is set for a step with measure: true.
	ElapsedMs *float64 `json:"elapsedMs"`
	Stdout    string   `json:"stdout"`
	Stderr    string   `json:"stderr"`
}

func (w *cliProcessWorld) providerScenario() *providerScenario {
	w.t.Helper()
	fixture := filepath.Join(w.t.TempDir(), "fixture")
	buildPrivateFixture(w.t, w.ctx, fixture, "../../test/fixtures/claude-hook-fixture")
	runtime := map[string]string{}
	for _, provider := range []string{"claude", "codex", "agy"} {
		dir := filepath.Join(w.sandbox, "runtime-"+provider)
		if err := os.Mkdir(dir, 0700); err != nil {
			w.t.Fatal(err)
		}
		runtime[provider] = filepath.Join(dir, provider)
		data, err := os.ReadFile(fixture)
		if err == nil {
			err = os.WriteFile(runtime[provider], data, 0700)
		}
		if err != nil {
			w.t.Fatal(err)
		}
	}
	server := tmuxtest.Start(w.t)
	// As in the Docker fixture, pane borders are on, so binding prints no hint.
	server.Run("set-option", "-gw", "pane-border-status", "top")
	return &providerScenario{w: w, server: server, runtime: runtime}
}

// flushStep makes a step wait until queued Stop writes are acknowledged.
func (p *providerScenario) flushStep(step map[string]any) map[string]any {
	step["waitForFlush"] = map[string]any{"directory": p.w.root}
	return step
}

// writeScenario stores steps for a runtime and returns the scenario and
// report paths.
func (p *providerScenario) writeScenario(name string, steps []map[string]any) (string, string) {
	p.w.t.Helper()
	scenario := filepath.Join(p.w.sandbox, name+"-scenario.json")
	data, err := json.Marshal(steps)
	if err == nil {
		err = os.WriteFile(scenario, data, 0600)
	}
	if err != nil {
		p.w.t.Fatal(err)
	}
	return scenario, filepath.Join(p.w.sandbox, name+"-report.json")
}

// run starts provider's runtime with HOME=home in a new pane, answers each
// checkpoint through its callback, and returns the staged report.
func (p *providerScenario) run(provider, home string, steps []map[string]any, checkpoints map[string]func()) []scenarioResult {
	p.w.t.Helper()
	scenario, report := p.writeScenario(provider+"-"+newUUID()[:8], steps)
	return p.launch(home, report, checkpoints, p.runtime[provider], p.w.executable, scenario, report)
}

// launch runs argv in a new shell pane with HOME=home and waits for report.
func (p *providerScenario) launch(home, report string, checkpoints map[string]func(), argv ...string) []scenarioResult {
	p.w.t.Helper()
	return p.launchIn(p.shell(), home, report, checkpoints, argv...)
}

// shell opens a retained interactive shell pane, as the e2e createShellPane
// does: a runtime it starts is reaped by that shell, which stays after it.
func (p *providerScenario) shell() string {
	return strings.TrimSpace(p.server.Run("new-window", "-d", "-P", "-F", "#{pane_id}", "-c", p.w.sandbox, "/bin/sh"))
}

// paneEnv is the environment a scenario command runs with.
func (p *providerScenario) paneEnv(home string) map[string]string {
	env := maps.Clone(p.w.env)
	env["PATH"] = clitest.ToolPath
	env["HOME"] = home
	// Like the e2e fixture, the provider pane carries no tmt run agent marker.
	delete(env, "TMT_AGENT")
	env["CODEX_HOME"] = filepath.Join(home, ".codex")
	env["CLAUDE_CONFIG_DIR"] = filepath.Join(home, ".claude")
	// The fixture reads the pane badge only on the Docker E2E socket; the
	// test reads it through badge instead.
	env["TMT_TEST_BADGE"] = "off"
	return env
}

// typeCommand runs argv with env from pane's shell and returns the log path,
// which ends with "exit <status>" once the shell has reaped the command.
// The command is sourced from a file: the shell itself is the parent, as
// with the e2e send-keys line, and no tty line limit applies.
func (p *providerScenario) typeCommand(pane string, env map[string]string, log string, argv ...string) {
	p.w.t.Helper()
	words := []string{"env"}
	for _, key := range slices.Sorted(maps.Keys(env)) {
		words = append(words, shellWord(key+"="+env[key]))
	}
	for _, word := range argv {
		words = append(words, shellWord(word))
	}
	script := strings.TrimSuffix(log, ".log") + ".sh"
	line := strings.Join(words, " ") + " >" + shellWord(log) + " 2>&1; echo \"exit $?\" >>" + shellWord(log) + "\n"
	if err := os.WriteFile(script, []byte(line), 0600); err != nil {
		p.w.t.Fatal(err)
	}
	p.pane = pane
	p.server.Run("send-keys", "-t", pane, "-l", ". "+shellWord(script))
	p.server.Run("send-keys", "-t", pane, "Enter")
}

// exitStatus waits until log records the reaped command's status.
func (p *providerScenario) exitStatus(log string) string {
	p.w.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, _ := os.ReadFile(log)
		text := string(data)
		if strings.HasSuffix(text, "\n") {
			lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
			if status, ok := strings.CutPrefix(lines[len(lines)-1], "exit "); ok {
				return status
			}
		}
		if time.Now().After(deadline) {
			p.w.t.Fatalf("%s: no exit status; output:\n%s", log, data)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// launchIn runs argv in pane's shell and waits for report.
func (p *providerScenario) launchIn(pane, home, report string, checkpoints map[string]func(), argv ...string) []scenarioResult {
	w := p.w
	w.t.Helper()
	output := strings.TrimSuffix(report, ".json") + ".log"
	p.typeCommand(pane, p.paneEnv(home), output, argv...)
	handled := map[string]bool{}
	deadline := time.Now().Add(45 * time.Second)
	for {
		for path, release := range checkpoints {
			if state, err := os.ReadFile(path); !handled[path] && err == nil && string(state) == "ready" {
				handled[path] = true
				release()
				if err := os.WriteFile(path, []byte("continue"), 0600); err != nil {
					w.t.Fatal(err)
				}
			}
		}
		if body, err := os.ReadFile(report); err == nil {
			var results []scenarioResult
			if err := json.Unmarshal(body, &results); err != nil {
				w.t.Fatalf("report %s: %v", body, err)
			}
			for path := range checkpoints {
				if !handled[path] && path != p.mayMiss {
					w.t.Fatalf("checkpoint %s was never reached", path)
				}
			}
			return results
		} else if !errors.Is(err, fs.ErrNotExist) {
			w.t.Fatal(err)
		}
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(output)
			screen := p.server.Run("capture-pane", "-p", "-t", pane)
			w.t.Fatalf("%s did not finish; runtime output:\n%s\npane:\n%s", filepath.Base(report), log, strings.TrimSpace(screen))
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func requireCleanResults(t *testing.T, results []scenarioResult, count int) {
	t.Helper()
	if len(results) != count {
		t.Fatalf("%d results, want %d: %+v", len(results), count, results)
	}
	for index, result := range results {
		if result.Code == nil || *result.Code != 0 || result.Stderr != "" {
			t.Fatalf("step %d: code %v stdout %q stderr %q", index, *result.Code, result.Stdout, result.Stderr)
		}
	}
}

// badge reads the last run's pane badge, as the fixture's report does on the
// Docker E2E socket.
func (p *providerScenario) badge() string {
	return p.badgeOf(p.pane)
}

func (p *providerScenario) badgeOf(pane string) string {
	return strings.TrimSpace(p.server.Run("show-options", "-p", "-qv", "-t", pane, tmux.BadgeOption))
}

// readScenarioReport reads a report a nested runtime staged.
func readScenarioReport(t *testing.T, report string) []scenarioResult {
	t.Helper()
	body, err := os.ReadFile(report)
	var results []scenarioResult
	if err == nil {
		err = json.Unmarshal(body, &results)
	}
	if err != nil {
		t.Fatalf("report %s: %v", report, err)
	}
	return results
}

// owner is a caller in the scenario server's first pane, as the e2e
// fixture's runJsonCli is: it initializes that server for the scenario.
func (p *providerScenario) owner() *cliProcessWorld {
	return p.callerIn(strings.TrimSpace(p.server.Run("display-message", "-p", "#{pane_id}")))
}

// callerIn is a caller whose tmux pane is pane, as runJsonCli with a pane.
func (p *providerScenario) callerIn(pane string) *cliProcessWorld {
	caller := *p.w
	caller.env = maps.Clone(p.w.env)
	caller.env["PATH"] = clitest.ToolPath
	caller.env["TMUX"] = p.server.Socket + "," + strings.TrimSpace(p.server.Run("display-message", "-p", "#{pid}")) + ",0"
	caller.env["TMUX_PANE"] = pane
	return &caller
}

// waitRuntimeExit waits until the last run's pane no longer runs provider.
func (p *providerScenario) waitRuntimeExit(provider string) {
	p.w.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for strings.TrimSpace(p.server.Run("display-message", "-p", "-t", p.pane, "#{pane_current_command}")) == provider {
		if time.Now().After(deadline) {
			p.w.t.Fatalf("%s runtime did not exit", provider)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
