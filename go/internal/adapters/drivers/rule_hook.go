package drivers

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const RuleHookInputLimit = 64 << 10

// RuleHook identifies a proposed shell call. The caller must independently
// verify the launch, process and session before recording any matches.
type RuleHook struct {
	Session string
	Event   core.DigestRuleEvent
}

// DecodeRuleHook accepts foreground Bash calls from the shell rule matcher. An empty event ID means
// there is no retry key and the call can only be observed.
func DecodeRuleHook(provider string, input []byte) (RuleHook, bool) {
	var wire struct {
		Name      string         `json:"hook_event_name"`
		AgentID   jsontext.Value `json:"agent_id"`
		AgentType jsontext.Value `json:"agent_type"`
		Session   string         `json:"session_id"`
		Tool      string         `json:"tool_name"`
		ID        string         `json:"tool_use_id"`
		Input     struct {
			Command    string         `json:"command"`
			Background jsontext.Value `json:"run_in_background"`
		} `json:"tool_input"`
	}
	if (provider != "claude" && provider != "codex") || len(input) > RuleHookInputLimit ||
		json.Unmarshal(input, &wire) != nil || wire.Name != "PreToolUse" || wire.Tool != "Bash" ||
		wire.AgentID != nil || wire.AgentType != nil || !core.ValidProviderSessionID(wire.Session) || len(wire.Input.Command) > 16384 ||
		strings.TrimSpace(wire.Input.Command) == "" || strings.ContainsRune(wire.Input.Command, 0) {
		return RuleHook{}, false
	}
	// An omitted flag is the default foreground call. Unknown values must
	// never turn a possible background watch into a block.
	if provider == "claude" && len(wire.Input.Background) != 0 && wire.Input.Background.Kind() != 'f' {
		return RuleHook{}, false
	}
	event := core.DigestRuleEvent{Kind: "hook", Tool: "shell", Command: wire.Input.Command}
	if wire.ID != "" {
		if len(wire.ID) > 256 || strings.TrimSpace(wire.ID) == "" || strings.ContainsFunc(wire.ID, unicode.IsControl) {
			return RuleHook{}, false
		}
		// The event column is bounded. Neither command text nor the current
		// revision participates in the retry key.
		sum := sha256.Sum256([]byte(provider + "\x00" + wire.Session + "\x00" + wire.ID))
		event.Id = hex.EncodeToString(sum[:])
	}
	return RuleHook{Session: wire.Session, Event: event}, true
}
