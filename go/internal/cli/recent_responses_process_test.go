//go:build (darwin || linux) && nativecompat && !trial

package cli

import (
	"fmt"
	"maps"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// The consent transition needs the shipped setup command. Both provider
// parents run the real hook and API in an isolated home, without a model.
func TestRecentResponsesProcess(t *testing.T) {
	for _, provider := range []string{"claude", "codex"} {
		t.Run(provider, func(t *testing.T) {
			t.Parallel()
			runCLIWorlds(t, false, func(t *testing.T, w *cliProcessWorld) {
				w.providerScenario().recentResponses(provider)
			})
		})
	}
}

func (p *providerScenario) recentResponses(provider string) {
	w := p.w
	t := w.t
	owner := p.owner()
	id := field(owner.jsonCommand("identity", "create", "Recent Reader"), "identity.id").(string)
	home := t.TempDir()
	tree := ".claude/projects/-workspace"
	if provider == "codex" {
		tree = ".codex/sessions"
	}
	session := probeNewSession
	transcript := filepath.Join(home, tree, session+".jsonl")
	hook := func(event, turn, text, sid string) map[string]any {
		step := map[string]any{
			"args": []string{"__hook", provider},
			"input": map[string]any{
				"hook_event_name": event, "session_id": sid, "turn_id": turn, "source": "startup",
				"transcript_path": transcript, "last_assistant_message": text,
			},
		}
		if event == "Stop" {
			return p.flushStep(step)
		}
		return step
	}
	read := map[string]any{"args": []string{"api"}, "input": map[string]any{"version": 1, "operation": "responses.recent", "input": map[string]any{"identityId": id}}}
	steps := []map[string]any{
		{"args": []string{"setup", provider, "--usage", "--yes", "--json"}},
		{"args": []string{"name", "Recent Reader", "-s", "--json"}},
		hook("SessionStart", "start", "", session),
	}
	texts := make([]string, 12)
	reads := make([]int, len(texts))
	checkpoints := map[string]func(){}
	for i := range texts {
		text := fmt.Sprintf("final-%d\r\nline\n", i)
		if i == 9 {
			text = strings.Repeat("x", 16382) + "🦀tail"
		} else if i >= 10 {
			text = "same text in two distinct turns"
		}
		texts[i] = text
		turn := fmt.Sprintf("turn-%d", i)
		path := filepath.Join(home, turn)
		checkpoints[path] = func() {
			record := jsonObject(t, string(mustRead(t, "testdata/runtime/claude-assistant-usage.jsonl")))
			record["sessionId"] = session
			record["message"].(map[string]any)["content"] = []any{map[string]any{"type": "thinking", "thinking": "not final text"}, map[string]any{"type": "text", "text": text}}
			writeFixture(t, transcript, string(mustJSON(t, record))+"\n")
		}
		stop := hook("Stop", turn, text, session)
		stop["checkpoint"] = path
		steps = append(steps, hook("UserPromptSubmit", turn, text, session), stop)
		reads[i] = len(steps)
		steps = append(steps, read)
	}
	retained := len(steps)
	const missed = "a distinct final whose prompt boundary was missed"
	steps = append(steps, hook("Stop", "turn-11", texts[11], session), read, hook("Stop", "turn-11", "foreign session", probeOldSession), read,
		hook("Stop", "turn-11", missed, session), read, hook("Stop", "turn-11", missed, session), read,
		map[string]any{"args": []string{"setup", provider, "--no-usage", "--yes", "--json"}},
		hook("UserPromptSubmit", "disabled", "disabled capture", session), hook("Stop", "disabled", "disabled capture", session), read)
	scenario, report := p.writeScenario(provider, steps)
	results := p.launch(home, report, checkpoints, "env", "PATH="+filepath.Dir(w.executable)+":"+p.paneEnv(home)["PATH"], p.runtime[provider], w.executable, scenario, report)
	if len(results) != len(steps) {
		t.Fatal(len(results))
	}
	for i, r := range results {
		if r.Code == nil || *r.Code != 0 {
			t.Fatalf("step %d failed: %+v", i, r)
		}
	}
	resource := func(i int) map[string]any { return jsonObject(t, results[i].Stdout) }
	equal := func(got, want any) {
		t.Helper()
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %.600v, want %.600v", got, want)
		}
	}
	responseID := regexp.MustCompile(`^rsp_[0-9]+$`)
	batchID := regexp.MustCompile(`^[0-9a-f-]{36}$`)
	for i, index := range reads {
		page := resource(index)
		equal(page["identityId"], id)
		equal(page["coverage"], map[string]any{"olderDropped": false})
		items := page["items"].([]any)
		equal(len(items), min(i+1, 10))
		for n, v := range items {
			item := v.(map[string]any)
			body := texts[i-n]
			original := len(body)
			if original > 16384 {
				body = strings.Repeat("x", 16382)
			}
			if !responseID.MatchString(item["responseId"].(string)) || !batchID.MatchString(item["inputBatchId"].(string)) {
				t.Fatal("invalid response or batch ID", i, n)
			}
			equal(item, map[string]any{
				"responseId": item["responseId"], "inputBatchId": item["inputBatchId"],
				"text": body, "endedMs": item["endedMs"].(float64), "provider": provider,
				"truncated": original > 16384, "originalBytes": float64(original), "sessionId": session,
			})
		}
	}
	final := resource(reads[11])
	equal(resource(retained+1), final)
	equal(resource(retained+3), final)
	previous := final["items"].([]any)
	next := resource(retained + 5)
	items := next["items"].([]any)
	first := items[0].(map[string]any)
	want := maps.Clone(previous[0].(map[string]any))
	if !responseID.MatchString(first["responseId"].(string)) || first["responseId"] == want["responseId"] {
		t.Fatal("missing distinct response")
	}
	want["responseId"], want["endedMs"] = first["responseId"], first["endedMs"].(float64)
	want["text"], want["truncated"], want["originalBytes"] = missed, false, float64(len(missed))
	equal(first, want)
	equal(items[1:], previous[:9])
	equal(resource(retained+7), next)
	disabled := resource(retained + 11)
	equal(disabled["capture"], map[string]any{"enabled": true})
	after := disabled["items"].([]any)
	requireSubset(t, after[0].(map[string]any), map[string]any{"text": "disabled capture", "provider": provider, "sessionId": session, "originalBytes": float64(len("disabled capture"))})
	equal(after[1:], items[:9])
	predicate := " WHERE identity_id=" + sqlText(id)
	if strings.Contains(string(mustJSON(t, w.rows("SELECT driver_state FROM identity_session_preferences"+predicate))), texts[11]) {
		t.Fatal("final leaked into preferences")
	}
	count := func(table, extra string) any {
		return w.rows("SELECT count(*) AS n FROM " + table + predicate + extra)[0]["n"]
	}
	equal(count("recent_responses", ""), int64(14))
	equal(count("capture_entries", " AND kind='final'"), int64(14))
	owner.jsonCommand("rm", "Recent Reader", "--force")
	equal(count("recent_responses", ""), int64(0))
}
