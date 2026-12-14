package cli

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const (
	claudeHookFirst  = "11111111-1111-4111-8111-111111111111"
	claudeHookSecond = "22222222-2222-4222-8222-222222222222"
)

func claudeHookStep(event, transition, session, model string) map[string]any {
	input := map[string]any{"hook_event_name": event, "session_id": session}
	if event == "SessionStart" {
		input["source"] = transition
	} else {
		input["reason"] = transition
	}
	if model != "" {
		input["model"] = model
	}
	return map[string]any{"args": []string{"__hook", "claude"}, "input": input}
}

func hookContext(t *testing.T, stdout string) string {
	t.Helper()
	var doc struct {
		Output struct {
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("hook stdout %q: %v", stdout, err)
	}
	return doc.Output.Context
}

// Ported: injects the bound identity, retains it through clear and fences
// stale end events.
func TestClaudeHooksProcessLifecycle(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		scenario := w.providerScenario()
		owner := scenario.owner()
		owner.jsonCommand("name", "Fixture owner", "-s")
		owner.jsonCommand("config", "set", "ui.paneBadge", "on", "--global")
		whoami := func() map[string]any { return map[string]any{"args": []string{"whoami", "--json"}} }
		// Each badge is read after its step, before the next one starts.
		badges := map[int]string{}
		steps := []map[string]any{
			claudeHookStep("SessionStart", "startup", claudeHookFirst, ""),
			{"args": []string{"name", "Hook Reader", "-s", "--json"}},
			// Claude reports the model on startup and may omit it after /clear.
			claudeHookStep("SessionStart", "startup", claudeHookFirst, "claude-opus-5"),
			whoami(),
			claudeHookStep("SessionEnd", "clear", claudeHookFirst, ""),
			claudeHookStep("SessionStart", "clear", claudeHookSecond, ""),
			whoami(),
			claudeHookStep("SessionEnd", "other", claudeHookFirst, ""),
			whoami(),
			claudeHookStep("SessionStart", "compact", claudeHookSecond, ""),
			claudeHookStep("SessionEnd", "other", claudeHookSecond, ""),
			whoami(),
		}
		checkpoints := map[string]func(){}
		for _, after := range []int{1, 2, 5, 7, 9, 10} {
			path := filepath.Join(w.sandbox, fmt.Sprintf("badge-%d", after))
			steps[after+1]["checkpoint"] = path
			checkpoints[path] = func() { badges[after] = scenario.badge() }
		}
		home := filepath.Join(w.sandbox, "home")
		results := scenario.run("claude", home, steps, checkpoints)
		if len(results) != 12 {
			t.Fatalf("%d results: %+v", len(results), results)
		}
		for index, result := range results {
			if result.Code == nil || *result.Code != 0 {
				t.Fatalf("step %d: %+v", index, result)
			}
		}
		program := filepath.Base(w.executable)
		if results[0].Stderr != "" || hookContext(t, results[0].Stdout) !=
			"TMT: this pane has no identity. If the user wants TMT messaging here, they can run: "+program+" name <name> (-s to save).\n" {
			t.Fatalf("unbound start: %+v", results[0])
		}
		identity := jsonObject(t, (results[1].Stdout))["id"].(string)
		idle := "Hook Reader (tmt)"
		running := "#[push-default]#[fg=green]●#[default]#[pop-default] " + idle
		if badges[1] != idle {
			t.Fatalf("bound badge %q", badges[1])
		}
		for _, index := range []int{2, 5, 9} {
			context := hookContext(t, results[index].Stdout)
			if results[index].Stderr != "" || badges[index] != running ||
				!strings.Contains(context, `TMT identity: "Hook Reader" (saved)`) || !strings.Contains(context, identity) {
				t.Fatalf("start %d: badge %q %+v", index, badges[index], results[index])
			}
		}
		for _, index := range []int{3, 6, 8, 11} {
			requireSubset(t, jsonObject(t, (results[index].Stdout)), map[string]any{"id": identity, "sessionState": "running"})
		}
		// The first conversation's late end is fenced; the second's own end idles.
		if results[7].Stdout != "" || !strings.Contains(results[7].Stderr, "continuing without context") || badges[7] != running {
			t.Fatalf("stale end: badge %q %+v", badges[7], results[7])
		}
		if results[10].Stdout != "" || results[10].Stderr != "" || badges[10] != idle {
			t.Fatalf("own end: badge %q %+v", badges[10], results[10])
		}
		got := w.rows("SELECT preferred_harness, remembered_harness, runtime_mode, provider_session_id, driver_state_version, driver_state, stale_at_ms " +
			"FROM identity_session_preferences WHERE identity_id = " + sqlText(identity))
		// The new session keeps the model no later start reported.
		want := []map[string]any{{"preferred_harness": "claude", "remembered_harness": "claude", "runtime_mode": "default",
			"provider_session_id": claudeHookSecond, "driver_state_version": int64(1), "driver_state": `{"model":"claude-opus-5"}`, "stale_at_ms": nil}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("preferences %v", got)
		}
	})
}

// Ported: records only the main provider of a pane; a nested provider is
// refused.
func TestClaudeHooksProcessNestedProvider(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		scenario := w.providerScenario()
		scenario.owner().jsonCommand("name", "Fixture owner", "-s")
		home := filepath.Join(w.sandbox, "home")
		// Each pane binds a new identity with no session, so only the
		// provider's position can refuse the same start that the control records.
		for _, c := range []struct{ name, inner, provider string }{
			{"claude-in-claude", "claude", "claude"},
			{"codex-in-claude", "codex", "codex"},
			{"main-claude", "", "claude"},
		} {
			start := map[string]any{"args": []string{"__hook", c.provider},
				"input": map[string]any{"hook_event_name": "SessionStart", "session_id": claudeHookFirst, "source": "startup"}}
			main, report := scenario.writeScenario(c.name, []map[string]any{
				{"args": []string{"name", c.name, "-s", "--json"}}, start, {"args": []string{"whoami", "--json"}},
			})
			var results []scenarioResult
			if c.inner == "" {
				results = scenario.launch(home, report, nil, scenario.runtime["claude"], w.executable, main, report)
			} else {
				outer, outerReport := scenario.writeScenario(c.name+"-outer", []map[string]any{{"args": []string{w.executable, main, report}}})
				nested := scenario.launch(home, outerReport, nil, scenario.runtime["claude"], scenario.runtime[c.inner], outer, outerReport)
				if len(nested) != 1 || nested[0].Code == nil || *nested[0].Code != 0 {
					t.Fatalf("%s outer: %+v", c.name, nested)
				}
				results = readScenarioReport(t, report)
			}
			if len(results) != 3 {
				t.Fatalf("%s: %+v", c.name, results)
			}
			for index, result := range results {
				if result.Code == nil || *result.Code != 0 {
					t.Fatalf("%s step %d: %+v", c.name, index, result)
				}
			}
			identity := jsonObject(t, (results[0].Stdout))["id"].(string)
			rows := w.rows(`SELECT b.runtime_state, b.runtime_pid, b.observed_provider_session_id,
				p.provider_session_id, p.remembered_harness FROM bindings b LEFT JOIN identity_session_preferences p
				ON p.identity_id = b.identity_id WHERE b.identity_id = ` + sqlText(identity))
			if len(rows) != 1 {
				t.Fatalf("%s rows %v", c.name, rows)
			}
			row := rows[0]
			session := jsonObject(t, (results[2].Stdout))["sessionState"]
			if c.inner == "" {
				if results[1].Stderr != "" || !strings.Contains(hookContext(t, results[1].Stdout), identity) ||
					row["runtime_state"] != "running" || row["observed_provider_session_id"] != claudeHookFirst ||
					row["provider_session_id"] != claudeHookFirst || row["remembered_harness"] != "claude" || session != "running" {
					t.Fatalf("%s: row %v session %v %+v", c.name, row, session, results[1])
				}
				continue
			}
			if results[1].Stdout != "" || results[1].Stderr != filepath.Base(w.executable)+": lifecycle context unavailable; continuing without context.\n" ||
				row["runtime_pid"] != nil || row["observed_provider_session_id"] != nil || row["runtime_state"] == "running" ||
				row["provider_session_id"] != nil || session == "running" {
				t.Fatalf("%s: row %v session %v %+v", c.name, row, session, results[1])
			}
		}
	})
}

func jsonObject(t *testing.T, text string) map[string]any {
	t.Helper()
	doc, ok := jsonValue(t, []byte(text)).(map[string]any)
	if !ok {
		t.Fatalf("not a JSON object: %q", text)
	}
	return doc
}
