package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// Ported from typescript/test/e2e/usage-hooks.e2e.test.ts: turn-end usage
// hooks from a verified provider runtime in a real pane (rule 3: the shared
// provider fixture drives the same hook path and asserts the same state).

type usageProvider struct {
	name, tree, line, appended  string
	usage, consumption, updated map[string]any
}

func usageProviders(t *testing.T) []usageProvider {
	t.Helper()
	const fixtures = "../../../rust/crates/tmt-adapters/src/runtime/fixtures"
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(fixtures, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	claude := strings.Split(strings.TrimRight(read("claude-usage-sequence.jsonl"), "\n"), "\n")
	codexLine := read("codex-token-count.jsonl")
	var updated map[string]any
	if err := json.Unmarshal([]byte(codexLine), &updated); err != nil {
		t.Fatal(err)
	}
	total := updated["payload"].(map[string]any)["info"].(map[string]any)["total_token_usage"].(map[string]any)
	total["output_tokens"] = total["output_tokens"].(float64) + 10
	total["total_tokens"] = total["total_tokens"].(float64) + 10
	appended, err := json.Marshal(updated)
	if err != nil {
		t.Fatal(err)
	}
	return []usageProvider{
		{name: "claude", tree: ".claude/projects/-workspace", line: claude[0] + "\n", appended: strings.Join(claude[1:], "\n") + "\n",
			usage:       map[string]any{"tokens": 355113.0},
			consumption: map[string]any{"inputTokens": 0.0, "outputTokens": 0.0, "cachedInputTokens": 0.0},
			updated:     map[string]any{"inputTokens": 5415987.0, "outputTokens": 5609.0, "cachedInputTokens": 5405674.0}},
		{name: "codex", tree: ".codex/sessions/2026/09/29", line: codexLine, appended: string(appended) + "\n",
			usage:       map[string]any{"tokens": 146577.0, "windowTokens": 258400.0},
			consumption: map[string]any{"inputTokens": 2674657871.0, "outputTokens": 6910968.0, "cachedInputTokens": 2624251008.0},
			updated:     map[string]any{"inputTokens": 2674657871.0, "outputTokens": 6910978.0, "cachedInputTokens": 2624251008.0}},
	}
}

const usageSession, usageOther = "55555555-5555-4555-8555-555555555555", "66666666-6666-4666-8666-666666666666"

// installTurnEndHook writes the owned Stop entry `tmt setup` leaves: usage
// is read only where it is installed (consent, #4914).
func installTurnEndHook(t *testing.T, w *cliProcessWorld, provider, home string) {
	t.Helper()
	settings := filepath.Join(home, ".claude", "settings.json")
	if provider == "codex" {
		settings = filepath.Join(home, ".codex", "hooks.json")
	}
	hooks, err := json.Marshal(map[string]any{"hooks": map[string]any{"Stop": []any{map[string]any{"hooks": []any{
		map[string]any{"type": "command", "command": shellWord(w.executable) + " __hook " + provider, "timeout": 3}}}}}})
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, settings, string(hooks))
}

func resumeOf(t *testing.T, stdout string) map[string]any {
	t.Helper()
	var doc struct {
		Identities []map[string]any `json:"identities"`
	}
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		t.Fatalf("ls %q: %v", stdout, err)
	}
	for _, identity := range doc.Identities {
		if identity["name"] == "Usage Reader" {
			resume, _ := identity["resume"].(map[string]any)
			return resume
		}
	}
	return nil
}

func sortedKeys(value map[string]any) []string {
	keys := make([]string, 0, len(value))
	for key := range value {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// Ported: records claude and codex usage only for the remembered conversation.
func TestUsageHooksProcessRememberedConversation(t *testing.T) {
	for _, provider := range usageProviders(t) {
		t.Run(provider.name, func(t *testing.T) {
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				// The fixture owner's own bound identity, as runJsonCli gives it.
				owner, _ := w.paneCaller()
				owner.jsonCommand("name", "Owner", "-s")
				scenario := w.providerScenario()
				sent := time.Now().UnixMilli()
				// The driver trusts transcripts by resolved path (macOS /var is a link).
				sandbox, err := filepath.EvalSymlinks(w.sandbox)
				if err != nil {
					t.Fatal(err)
				}
				home := filepath.Join(sandbox, provider.name+" home")
				tree := filepath.Join(home, provider.tree)
				transcript := filepath.Join(tree, usageSession+".jsonl")
				outside := filepath.Join(sandbox, "outside.jsonl")
				writeFixture(t, transcript, "{\"type\":\"user\"}\n"+provider.line)
				writeFixture(t, outside, provider.line)
				installTurnEndHook(t, w, provider.name, home)
				hook := func(input map[string]any) map[string]any {
					if _, ok := input["session_id"]; !ok {
						input["session_id"] = usageSession
					}
					return map[string]any{"args": []string{"__hook", provider.name}, "input": input}
				}
				stop := func(path any, id string) map[string]any {
					return scenario.flushStep(hook(map[string]any{"hook_event_name": "Stop", "session_id": id, "transcript_path": path}))
				}
				list := map[string]any{"args": []string{"ls", "--json"}}
				checkpoint := filepath.Join(w.sandbox, provider.name+"-append-ready")
				appendStep := stop(transcript, usageSession)
				appendStep["checkpoint"] = checkpoint
				results := scenario.run(provider.name, home, []map[string]any{
					{"args": []string{"name", "Usage Reader", "-s", "--json"}},
					hook(map[string]any{"hook_event_name": "SessionStart", "source": "startup", "model": "model-a"}),
					stop(transcript, usageSession),
					list,
					// A late turn end from another conversation, a path outside the
					// driver's tree and a missing file change nothing, silently.
					stop(transcript, usageOther),
					stop(outside, usageSession),
					stop(filepath.Join(tree, "missing.jsonl"), usageSession),
					stop(nil, usageSession),
					list,
					// Append after the admitted baseline, then replay the unchanged Stop.
					appendStep,
					list,
					stop(transcript, usageSession),
					list,
					// A compacted context drops usage; the model and consumption stay (#5122).
					hook(map[string]any{"hook_event_name": "SessionStart", "source": "compact", "model": "model-a"}),
					list,
				}, map[string]func(){checkpoint: func() {
					file, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0)
					if err == nil {
						_, err = file.WriteString(provider.appended)
						err = errorsJoin(err, file.Close())
					}
					if err != nil {
						t.Fatal(err)
					}
				}})
				requireCleanResults(t, results, 15)
				// Turn ends print nothing: Stop output could carry a decision.
				for _, index := range []int{2, 4, 5, 6, 7, 9, 11} {
					if results[index].Stdout != "" {
						t.Fatalf("step %d printed %q", index, results[index].Stdout)
					}
				}
				recorded := resumeOf(t, results[3].Stdout)
				requireSubset(t, recorded, map[string]any{"driver": provider.name, "model": "model-a"})
				usage, _ := recorded["usage"].(map[string]any)
				requireSubset(t, usage, provider.usage)
				wantUsageKeys := append(sortedKeys(provider.usage), "observedAtMs")
				slices.Sort(wantUsageKeys)
				if !slices.Equal(sortedKeys(usage), wantUsageKeys) {
					t.Fatalf("usage keys %v", sortedKeys(usage))
				}
				consumption, _ := recorded["consumption"].(map[string]any)
				requireSubset(t, consumption, provider.consumption)
				requireSubset(t, consumption, map[string]any{"sequence": 1.0, "complete": false, "gap": true})
				if _, ok := consumption["observedAtMs"].(float64); !ok || !regexp.MustCompile(`^[0-9a-f-]{36}$`).MatchString(consumption["epoch"].(string)) {
					t.Fatalf("consumption %v", consumption)
				}
				wantKeys := []string{"cacheWriteTokens", "cachedInputTokens", "complete", "epoch", "gap", "inputTokens", "observedAtMs", "outputTokens", "sequence"}
				if provider.name == "claude" {
					wantKeys = append(wantKeys, "deltaByModel", "modelId")
				}
				slices.Sort(wantKeys)
				if !slices.Equal(sortedKeys(consumption), wantKeys) {
					t.Fatalf("consumption keys %v, want %v", sortedKeys(consumption), wantKeys)
				}
				if again := resumeOf(t, results[8].Stdout); !reflect.DeepEqual(again, recorded) {
					t.Fatalf("ignored turn ends changed resume:\n%v\n%v", again, recorded)
				}
				updated, _ := resumeOf(t, results[10].Stdout)["consumption"].(map[string]any)
				requireSubset(t, updated, provider.updated)
				requireSubset(t, updated, map[string]any{"epoch": consumption["epoch"], "sequence": 2.0, "complete": true, "gap": false})
				if replay := resumeOf(t, results[12].Stdout)["consumption"]; !reflect.DeepEqual(replay, updated) {
					t.Fatalf("replay changed consumption %v", replay)
				}
				compacted := resumeOf(t, results[14].Stdout)
				if _, has := compacted["usage"]; has || compacted["model"] != "model-a" || !reflect.DeepEqual(compacted["consumption"], updated) {
					t.Fatalf("compacted %v", compacted)
				}
				var identity struct {
					ID string `json:"id"`
				}
				if err := json.Unmarshal([]byte(results[0].Stdout), &identity); err != nil || identity.ID == "" {
					t.Fatalf("name %q", results[0].Stdout)
				}
				// The compacting start reported its model, so it is also the last
				// observed model (driver state v5), and ls projects the same fact.
				rows := w.rows("SELECT driver_state_version, driver_state FROM identity_session_preferences WHERE identity_id = " + sqlText(identity.ID))
				if len(rows) != 1 || rows[0]["driver_state_version"] != int64(5) {
					t.Fatalf("driver state %v", rows)
				}
				var state map[string]any
				if err := json.Unmarshal([]byte(rows[0]["driver_state"].(string)), &state); err != nil || state["consumption"] == nil {
					t.Fatalf("driver state %v", rows[0])
				}
				observed, _ := state["observed"].(map[string]any)
				at, _ := observed["observedAtMs"].(float64)
				if len(state) != 3 || state["model"] != "model-a" || observed["model"] != "model-a" || len(observed) != 2 ||
					int64(at) < sent || int64(at) > time.Now().UnixMilli() || !reflect.DeepEqual(compacted["observedModel"], observed) {
					t.Fatalf("driver state %v, ls %v", state, compacted["observedModel"])
				}
			})
		})
	}
}

func errorsJoin(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}
