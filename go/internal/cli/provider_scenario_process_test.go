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

	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// providerScenario runs the e2e image's provider runtime,
// go/test/fixtures/claude-hook-fixture, installed as `claude` or `codex`, in
// a private tmux pane: each scenario step runs the arm's CLI from inside that
// provider process and the fixture stages one {code, badge, stdout, stderr}
// report, as typescript/test/e2e does with /opt/tmt-tests/claude and
// /opt/tmt-tests/hook-runtime/codex. Hook admission finds the provider by
// that process name in the caller's ancestry.
type providerScenario struct {
	w       *cliProcessWorld
	server  *tmuxtest.Server
	runtime map[string]string
}

type scenarioResult struct {
	Code   *int   `json:"code"`
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
}

func (w *cliProcessWorld) providerScenario() *providerScenario {
	w.t.Helper()
	fixture := filepath.Join(w.t.TempDir(), "fixture")
	buildPrivateFixture(w.t, w.ctx, fixture, "../../test/fixtures/claude-hook-fixture")
	runtime := map[string]string{}
	for _, provider := range []string{"claude", "codex"} {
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

// run starts provider's runtime with HOME=home in a new pane, answers each
// checkpoint through its callback, and returns the staged report.
func (p *providerScenario) run(provider, home string, steps []map[string]any, checkpoints map[string]func()) []scenarioResult {
	w := p.w
	w.t.Helper()
	name := provider + "-" + strings.ReplaceAll(newUUID()[:8], "-", "")
	scenario := filepath.Join(w.sandbox, name+"-scenario.json")
	report := filepath.Join(w.sandbox, name+"-report.json")
	data, err := json.Marshal(steps)
	if err == nil {
		err = os.WriteFile(scenario, data, 0600)
	}
	if err != nil {
		w.t.Fatal(err)
	}
	env := maps.Clone(w.env)
	env["PATH"] = clitest.ToolPath
	env["HOME"] = home
	// Like the e2e fixture, the provider pane carries no tmt run agent marker.
	delete(env, "TMT_AGENT")
	env["CODEX_HOME"] = filepath.Join(home, ".codex")
	env["CLAUDE_CONFIG_DIR"] = filepath.Join(home, ".claude")
	// The fixture reads the pane badge only on the Docker E2E socket.
	env["TMT_TEST_BADGE"] = "off"
	words := []string{"env"}
	for _, key := range slices.Sorted(maps.Keys(env)) {
		words = append(words, shellWord(key+"="+env[key]))
	}
	words = append(words, shellWord(p.runtime[provider]), shellWord(w.executable), shellWord(scenario), shellWord(report))
	output := filepath.Join(w.sandbox, name+".log")
	command := strings.Join(words, " ") + " >" + shellWord(output) + " 2>&1; echo \"exit $?\" >>" + shellWord(output)
	p.server.Run("new-window", "-d", "-c", w.sandbox, command)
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
				if !handled[path] {
					w.t.Fatalf("checkpoint %s was never reached", path)
				}
			}
			return results
		} else if !errors.Is(err, fs.ErrNotExist) {
			w.t.Fatal(err)
		}
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(output)
			w.t.Fatalf("%s scenario did not finish; runtime output:\n%s", provider, log)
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
