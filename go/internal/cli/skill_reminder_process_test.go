//go:build darwin || linux

package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Ported: native passive skill guidance (skill-reminder.e2e): warns only on
// an eligible terminal command without mutating stale guidance or storage.
func TestSkillReminderProcess(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		base, server := w.paneCaller()
		home := base.env["HOME"]
		provider := map[string]string{
			"PI_CODING_AGENT_DIR": filepath.Join(home, ".pi"),
			"OPENCODE_CONFIG_DIR": filepath.Join(home, ".opencode"),
		}
		for key, value := range provider {
			base.env[key] = value
		}
		stale := filepath.Join(home, ".claude", "skills", "tmt")
		staleFile := filepath.Join(stale, "SKILL.md")
		writeFixture(t, staleFile, "user-maintained stale guidance")
		for _, scenario := range []struct {
			name           string
			args           []string
			terminal, warn bool
		}{
			{"eligible", []string{"config", "show"}, true, true},
			{"machine", []string{"config", "show", "--json"}, true, false},
			{"redirected", []string{"config", "show"}, false, false},
			{"help", []string{"help"}, true, false},
		} {
			var output string
			if scenario.terminal {
				pane, loop := w.runLoopPane(base, server, nil)
				if code := loop.start(scenario.args...).wait(); code != "0" {
					t.Fatalf("%s: exit %s", scenario.name, code)
				}
				output = server.Run("capture-pane", "-p", "-J", "-S", "-", "-t", pane)
			} else {
				result := base.run(scenario.args...)
				if result.ExitCode != 0 {
					t.Fatalf("%s: %+v", scenario.name, result)
				}
				output = string(result.Stdout) + string(result.Stderr)
			}
			if scenario.warn {
				for _, want := range []string{
					"warning: Skill guidance needs inspection at " + stale + " (1 location(s))",
					"hint: run " + w.binary + " install for the intended provider; inspect conflicts before using --force, then reload the agent",
				} {
					if !strings.Contains(output, want) {
						t.Fatalf("%s lacks %q:\n%s", scenario.name, want, output)
					}
				}
			} else if strings.Contains(output, "Skill guidance needs inspection") {
				t.Fatalf("%s warned:\n%s", scenario.name, output)
			}
			switch scenario.name {
			case "machine":
				var doc map[string]any
				if err := json.Unmarshal([]byte(strings.TrimSpace(output)), &doc); err != nil {
					t.Fatalf("machine output %q: %v", output, err)
				}
				requireSubset(t, doc, map[string]any{"resolved.ui.paneBadge": "on"})
			case "help":
			default:
				if !strings.Contains(output, "SETTINGS\n") {
					t.Fatalf("%s lacks SETTINGS:\n%s", scenario.name, output)
				}
			}
			if string(mustRead(t, staleFile)) != "user-maintained stale guidance" {
				t.Fatal("stale guidance changed")
			}
			if _, err := os.Stat(w.database); !os.IsNotExist(err) {
				t.Fatalf("%s created storage: %v", scenario.name, err)
			}
		}
	})
}
