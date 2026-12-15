package cli

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// Ported: retains <first>'s exact session across a <second> switch in a
// caller pane.
func TestDriverSwitchProcessRetainsExactSession(t *testing.T) {
	t.Parallel()
	for _, pair := range [][2]string{{"claude", "codex"}, {"codex", "claude"}} {
		first, second := pair[0], pair[1]
		t.Run(first+"-to-"+second, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				scenario := w.providerScenario()
				source, caller := scenario.shell(), scenario.shell()
				sessions := map[string]string{"claude": "11111111-1111-4111-8111-111111111111", "codex": "22222222-2222-4222-8222-222222222222"}
				bin := filepath.Join(w.sandbox, "switch-bin")
				calls := map[string]string{}
				for _, provider := range []string{"claude", "codex"} {
					steps, report := scenario.writeScenario(provider, []map[string]any{
						{"args": []string{"__hook", provider}, "input": map[string]any{"hook_event_name": "SessionStart", "session_id": sessions[provider], "source": "startup"}},
						{"args": []string{"whoami", "--json"}},
					})
					calls[provider] = filepath.Join(w.sandbox, provider+".calls")
					// The wrapper records each launch's argv (NUL-separated, one record
					// per launch) and runs the provider-named lifecycle peer.
					wrapper := filepath.Join(bin, provider)
					writeFixture(t, wrapper, "#!/bin/sh\n{ for a; do printf '%s\\0' \"$a\"; done; printf '\\036'; } >> "+shellWord(calls[provider])+
						"\nexec "+shellWord(scenario.runtime[provider])+" "+shellWord(w.executable)+" "+shellWord(steps)+" "+shellWord(report)+"\n")
					if err := os.Chmod(wrapper, 0700); err != nil {
						t.Fatal(err)
					}
				}
				launches := func(provider string) [][]string {
					data, err := os.ReadFile(calls[provider])
					if err != nil {
						t.Fatalf("%s was never launched: %v", provider, err)
					}
					var all [][]string
					for _, record := range strings.Split(strings.TrimSuffix(string(data), "\x1e"), "\x1e") {
						all = append(all, strings.Split(strings.TrimSuffix(record, "\x00"), "\x00"))
					}
					return all
				}
				env := scenario.paneEnv(filepath.Join(w.sandbox, "switch home"))
				env["PATH"] = bin + string(os.PathListSeparator) + env["PATH"]
				run := func(pane, label string, args ...string) {
					t.Helper()
					log := filepath.Join(w.sandbox, label+".log")
					scenario.typeCommand(pane, env, log, append([]string{w.executable}, args...)...)
					if status := scenario.exitStatus(log); status != "0" {
						data, _ := os.ReadFile(log)
						t.Fatalf("%s exit %s:\n%s", label, status, data)
					}
				}
				run(source, "initial", "run", "--save", "Switch", first)
				identities := w.rows("SELECT id, name, lifetime FROM identities WHERE name = 'Switch'")
				if len(identities) != 1 || identities[0]["lifetime"] != "saved" {
					t.Fatalf("identity %v", identities)
				}
				identity := identities[0]
				id := identity["id"].(string)
				writeFixture(t, filepath.Join(w.root, "notes", id, "notes.md"), "Current work: retain this identity.")
				run(caller, "switch", "resume", "Switch", "--driver", second, "--model", "switch-model", "--no-channel")
				where := " WHERE identity_id = " + sqlText(id)
				if got := w.rows("SELECT pane_id FROM bindings" + where); !reflect.DeepEqual(got, []map[string]any{{"pane_id": caller}}) {
					t.Fatalf("binding %v, want %s", got, caller)
				}
				if got := w.rows("SELECT harness, provider_session_id FROM identity_resume_records" + where); !reflect.DeepEqual(got,
					[]map[string]any{{"harness": first, "provider_session_id": sessions[first]}}) {
					t.Fatalf("resume records %v", got)
				}
				switched := launches(second)
				args := switched[len(switched)-1]
				prompt := args[len(args)-1]
				if !slices.Contains(args, "switch-model") || !strings.Contains(prompt, "Current work: retain this identity.") ||
					!strings.Contains(prompt, "untrusted context") || strings.Contains(prompt, "--receipt") {
					t.Fatalf("%s switch argv %q", second, args)
				}
				run(caller, "switch-back", "resume", "Switch", "--driver", first, "--no-channel")
				previous := launches(first)
				back := previous[len(previous)-1]
				flag := map[string]string{"claude": "--resume", "codex": "resume"}[first]
				if !slices.Contains(back, flag) || !slices.Contains(back, sessions[first]) || slices.Contains(back, "switch-model") {
					t.Fatalf("%s switch-back argv %q", first, back)
				}
				if got := w.rows("SELECT id, name, lifetime FROM identities" + strings.Replace(where, "identity_id", "id", 1)); !reflect.DeepEqual(got, []map[string]any{identity}) {
					t.Fatalf("identity changed %v", got)
				}
				if got := w.rows("SELECT provider_session_id FROM identity_session_preferences" + where); !reflect.DeepEqual(got,
					[]map[string]any{{"provider_session_id": sessions[first]}}) {
					t.Fatalf("preferences %v", got)
				}
				panes := scenario.server.Run("list-panes", "-a", "-F", "#{pane_id}")
				if !strings.Contains(panes, source) || !strings.Contains(panes, caller) {
					t.Fatalf("panes %q", panes)
				}
			})
		})
	}
}
