package cli

import (
	"encoding/json"
	"fmt"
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
	t.Parallel()
	for _, provider := range usageProviders(t) {
		t.Run(provider.name, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				scenario := w.providerScenario()
				// The fixture owner's own bound identity, as runJsonCli gives it.
				scenario.owner().jsonCommand("name", "Owner", "-s")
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

// Ported: samples <provider> before Stop (claude: and seeds closed history
// without recounting). The foreground tmt run owner samples the transcript
// while the runtime holds its Stop at a checkpoint.
func TestUsageHooksProcessSamplesBeforeStop(t *testing.T) {
	t.Parallel()
	for _, provider := range usageProviders(t) {
		t.Run(provider.name, func(t *testing.T) {
			t.Parallel()
			forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
				scenario := w.providerScenario()
				sandbox, err := filepath.EvalSymlinks(w.sandbox)
				if err != nil {
					t.Fatal(err)
				}
				home := filepath.Join(sandbox, "sampling-home")
				name := usageSession + ".jsonl"
				if provider.name == "codex" {
					name = "rollout-2026-10-04-" + name
				}
				transcript := filepath.Join(home, provider.tree, name)
				writeFixture(t, transcript, provider.line)
				installTurnEndHook(t, w, provider.name, home)
				hook := func(event string) map[string]any {
					return map[string]any{"args": []string{"__hook", provider.name}, "input": map[string]any{
						"hook_event_name": event, "session_id": usageSession, "turn_id": usageOther,
						"source": "startup", "model": "model-a", "transcript_path": transcript}}
				}
				appendReady := filepath.Join(w.sandbox, "append-ready")
				stopReady := filepath.Join(w.sandbox, "stop-ready")
				held := hook("Stop")
				held["checkpoint"] = stopReady
				scenarioPath, report := scenario.writeScenario("sample", []map[string]any{
					hook("SessionStart"), hook("UserPromptSubmit"),
					{"checkpoint": appendReady, "args": []string{"whoami", "--json"}},
					held, {"args": []string{"ls", "--json"}}, hook("Stop"), {"args": []string{"ls", "--json"}},
				})
				type source struct {
					identity string
					sampled  int64
					output   float64
				}
				latest := func() *source {
					rows := w.rows("SELECT s.identity_id, s.sampled_at_ms, s.latest FROM consumption_sources s JOIN identities i ON i.id = s.identity_id WHERE i.name = 'Sample Reader'")
					if len(rows) == 0 || rows[0]["latest"] == nil {
						return nil
					}
					var doc struct {
						Consumption struct {
							Output float64 `json:"outputTokens"`
						} `json:"consumption"`
					}
					if err := json.Unmarshal([]byte(rows[0]["latest"].(string)), &doc); err != nil {
						t.Fatal(err)
					}
					return &source{rows[0]["identity_id"].(string), rows[0]["sampled_at_ms"].(int64), doc.Consumption.Output}
				}
				poll := func(what string, limit time.Duration, done func() bool) {
					t.Helper()
					deadline := time.Now().Add(limit)
					for !done() {
						if time.Now().After(deadline) {
							t.Fatalf("%s: timed out", what)
						}
						time.Sleep(50 * time.Millisecond)
					}
				}
				var observed *source
				var live map[string]any
				history := map[string]any{}
				results := scenario.launch(home, report, map[string]func(){
					appendReady: func() {
						if _, err := os.Stat(report); err == nil {
							t.Fatal("report before Stop")
						}
						file, err := os.OpenFile(transcript, os.O_APPEND|os.O_WRONLY, 0)
						if err == nil {
							_, err = file.WriteString(provider.appended)
							err = errorsJoin(err, file.Close())
						}
						if err != nil {
							t.Fatal(err)
						}
						poll("foreground counter advanced before Stop", 8500*time.Millisecond, func() bool {
							observed = latest()
							return observed != nil && observed.output == provider.updated["outputTokens"]
						})
						listed := scenario.owner().jsonCommand("ls")
						for _, item := range listed["identities"].([]any) {
							if row := item.(map[string]any); row["name"] == "Sample Reader" {
								live = row
							}
						}
						requireSubset(t, live, map[string]any{"session.activity.state": "working"})
						if consumption := field(live, "resume.consumption").(map[string]any); !subsetOf(provider.updated, consumption) {
							t.Fatalf("live consumption %v, want %v", consumption, provider.updated)
						}
					},
					stopReady: func() {
						if provider.name != "claude" {
							return
						}
						// One real closed-bucket history control; the arithmetic is
						// also covered with explicit timestamps in unit tests.
						poll("sample bucket closed with confirmed coverage", 7*time.Second, func() bool {
							through := time.Now().UnixMilli() / 5000 * 5000
							rows := w.rows(fmt.Sprintf("SELECT coalesce(SUM(covered_ms), 0) AS covered FROM consumption_buckets WHERE identity_id = %s AND from_ms < %d",
								sqlText(observed.identity), through))
							return through > observed.sampled/5000*5000 && rows[0]["covered"].(int64) > 0
						})
						request, _ := json.Marshal(map[string]any{"version": 1, "operation": "consumption.history",
							"input": map[string]any{"identityIds": []string{observed.identity}, "windowsMs": []int{60000}, "maxBuckets": 120}})
						result, err := w.start(w.sandbox, map[string]string{"HOME": home, "CLAUDE_CONFIG_DIR": filepath.Join(home, ".claude")}, request, "api")
						if err != nil || result.ExitCode != 0 {
							t.Fatalf("history: %v %+v", err, result)
						}
						history = jsonObject(t, string(result.Stdout))
					},
				}, w.executable, "run", "--no-channel", "--save", "Sample Reader", scenario.runtime[provider.name], w.executable, scenarioPath, report)
				scenario.waitRuntimeExit(provider.name)
				// The original child exited and the launcher reaped it with status 0.
				log := strings.TrimSuffix(report, ".json") + ".log"
				poll("launcher exit", 5*time.Second, func() bool {
					data, _ := os.ReadFile(log)
					return strings.Contains(string(data), "exit ")
				})
				if data, _ := os.ReadFile(log); !strings.HasSuffix(string(data), "exit 0\n") {
					t.Fatalf("launcher: %s", data)
				}
				requireCleanResults(t, results, 7)
				if results[3].Stdout != "" || results[5].Stdout != "" {
					t.Fatalf("Stop printed: %+v", results)
				}
				consumption := func(index int) any {
					return activityRow(t, results[index].Stdout, "Sample Reader")["resume"].(map[string]any)["consumption"]
				}
				if want := field(live, "resume.consumption"); !reflect.DeepEqual(consumption(4), want) || !reflect.DeepEqual(consumption(6), want) {
					t.Fatalf("Stop recounted: %v, %v, live %v", consumption(4), consumption(6), want)
				}
				if got := w.rows("SELECT runtime_state FROM bindings WHERE identity_id = " + sqlText(observed.identity)); !reflect.DeepEqual(got, []map[string]any{{"runtime_state": "ended"}}) {
					t.Fatalf("binding %v", got)
				}
				delta := func(key string) int64 {
					return int64(provider.updated[key].(float64) - provider.consumption[key].(float64))
				}
				totals := w.rows("SELECT SUM(input_tokens) AS input, SUM(output_tokens) AS output FROM consumption_buckets WHERE identity_id = " + sqlText(observed.identity))
				if !reflect.DeepEqual(totals, []map[string]any{{"input": delta("inputTokens"), "output": delta("outputTokens")}}) {
					t.Fatalf("bucket totals %v", totals)
				}
				if provider.name == "claude" {
					seeded := history["identities"].([]any)[0].(map[string]any)
					if !subsetOf(provider.updated, field(seeded, "latest.consumption").(map[string]any)) ||
						seeded["lastSampleAtMs"].(float64) >= history["throughMs"].(float64) {
						t.Fatalf("seeded %v", seeded)
					}
					var input, output, covered float64
					for _, item := range seeded["windows"].([]any)[0].(map[string]any)["buckets"].([]any) {
						bucket := item.(map[string]any)
						input += bucket["inputTokens"].(float64)
						output += bucket["outputTokens"].(float64)
						covered += bucket["coveredMs"].(float64)
					}
					if int64(input) != delta("inputTokens") || int64(output) != delta("outputTokens") || covered <= 0 {
						t.Fatalf("history buckets input %v output %v covered %v", input, output, covered)
					}
				}
			})
		})
	}
}

func subsetOf(want, got map[string]any) bool {
	for key, value := range want {
		if !reflect.DeepEqual(got[key], value) {
			return false
		}
	}
	return true
}
