package drivers

import (
	"strings"
	"testing"
)

// Documented examples, not live captures. See code.claude.com/docs/en/hooks
// and developers.openai.com/codex/hooks, PreToolUse.
func TestRuleHookEnvelope(t *testing.T) {
	const claude = `{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"Bash","tool_use_id":"toolu_1","tool_input":{"command":"gh run watch 123","description":"watch"}}`
	const codex = `{"hook_event_name":"PreToolUse","session_id":"s","turn_id":"turn","tool_name":"Bash","tool_use_id":"call_1","tool_input":{"command":"gh run watch 123","cwd":"/repo"}}`
	for provider, body := range map[string]string{"claude": claude, "codex": codex} {
		t.Run(provider, func(t *testing.T) {
			decode := func(raw string) RuleHook {
				t.Helper()
				h, ok := DecodeRuleHook(provider, []byte(raw))
				if !ok || h.Event.Kind != "hook" || h.Event.Tool != "shell" {
					t.Fatal("missing shell event")
				}
				return h
			}
			h := decode(body)
			if h.Session != "s" || h.Event.Command != "gh run watch 123" || h.Event.Id == "" {
				t.Fatal("missing shell coordinates")
			}
			if decode(body).Event.Id != h.Event.Id || decode(strings.Replace(body, `"s"`, `"other"`, 1)).Event.Id == h.Event.Id || decode(strings.Replace(body, "_1", "_2", 1)).Event.Id == h.Event.Id {
				t.Fatal("unstable or unscoped retry key")
			}
			if decode(strings.Replace(body, "tool_use_id", "missing", 1)).Event.Id != "" {
				t.Fatal("fabricated a stable ID")
			}
			for _, bad := range []string{
				body + "{}",
				strings.Replace(body, `"tool_name":`, `"agent_id":"child","tool_name":`, 1),
				strings.Replace(body, "PreToolUse", "PostToolUse", 1),
				strings.Replace(body, "Bash", "apply_patch", 1),
				strings.Replace(body, "session_id", "missing", 1),
				strings.Replace(body, `"command":`, `"command":"other","command":`, 1),
				strings.Replace(body, "gh run watch 123", strings.Repeat("a", 16385), 1),
				body + strings.Repeat(" ", RuleHookInputLimit),
			} {
				if _, ok := DecodeRuleHook(provider, []byte(bad)); ok {
					t.Error("accepted invalid shell event")
				}
			}
		})
	}
	if _, ok := DecodeRuleHook("agy", []byte(claude)); ok {
		t.Fatal("accepted unsupported provider")
	}
}

func TestRuleHookClaudeForegroundOnly(t *testing.T) {
	const foreground = `{"hook_event_name":"PreToolUse","session_id":"s","tool_use_id":"toolu_watch","tool_name":"Bash","tool_input":{"command":"gh run watch 123","run_in_background":false}}`
	if h, ok := DecodeRuleHook("claude", []byte(foreground)); !ok || h.Event.Command != "gh run watch 123" {
		t.Fatal("lost foreground watch")
	}
	for name, body := range map[string]string{
		"background": strings.Replace(foreground, "false", "true", 1),
		"malformed":  strings.Replace(foreground, "false", `"false"`, 1),
		"null":       strings.Replace(foreground, "false", "null", 1),
		"monitor":    `{"hook_event_name":"PreToolUse","session_id":"s","tool_use_id":"toolu_watch","tool_name":"Monitor","tool_input":{"command":"gh run watch 123"}}`,
	} {
		if h, ok := DecodeRuleHook("claude", []byte(body)); ok || h != (RuleHook{}) {
			t.Errorf("%s produced a rule event", name)
		}
	}
}
