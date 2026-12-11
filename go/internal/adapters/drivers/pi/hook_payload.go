package pi

import (
	"encoding/json/jsontext"
	json "encoding/json/v2"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/runtime/usage"
	"github.com/tmt-ninja/tmt/go/internal/core"
)

const (
	hookInputLimit = 64 * 1024
	hookFinalLimit = 16 * 1024
)

type HookKind string

const (
	HookSessionStart    HookKind = "session_start"
	HookSessionShutdown HookKind = "session_shutdown"
	HookBeforeAgent     HookKind = "before_agent_start"
	HookAgentSettled    HookKind = "agent_settled"
	HookPromptStart     HookKind = "ui_prompt_start"
	HookPromptEnd       HookKind = "ui_prompt_end"
	HookModelSelect     HookKind = "model_select"
)

type HookTransition string

const (
	HookStarted HookTransition = "started"
	HookResumed HookTransition = "resumed"
	HookCleared HookTransition = "cleared"
	HookForked  HookTransition = "forked"
	HookEnded   HookTransition = "ended"
)

type HookActivity string

const (
	HookTurnStarted HookActivity = "turn-started"
	HookInputPrompt HookActivity = "input-prompt"
	HookToolEnded   HookActivity = "tool-finished"
	HookTurnEnded   HookActivity = "turn-ended"
)

// Hook is decoded provider evidence. The caller must verify the runtime and
// exact admitted binding before applying any session, activity or turn event.
type Hook struct {
	Kind          HookKind
	Session       string
	Model         string
	Transition    HookTransition
	StartupReady  bool
	Activity      HookActivity
	InitialPrompt bool
	Prompt        string
	SourcePath    *string
	Turn          *HookTurn
}

type HookTurn struct {
	Interrupted bool
	Final       *core.HookFinalText
}

type hookPayload struct {
	Event         HookKind       `json:"event"`
	Session       string         `json:"session_id"`
	SessionFile   *string        `json:"session_file"`
	Reason        *string        `json:"reason"`
	Model         *string        `json:"model"`
	StartupReady  jsontext.Value `json:"startup_ready"`
	Idle          jsontext.Value `json:"idle"`
	Aborted       jsontext.Value `json:"aborted"`
	Prompt        *string        `json:"prompt"`
	FinalText     *string        `json:"final_text"`
	FinalTextSize *uint64        `json:"final_text_bytes"`
}

// DecodeHook mirrors native Pi lifecycle, activity and turn decoding without
// opening the provider's session file or granting authority to its coordinates.
func DecodeHook(payload []byte) (Hook, bool) {
	var wire hookPayload
	if len(payload) > hookInputLimit || !utf8.Valid(payload) || json.Unmarshal(payload, &wire) != nil ||
		len(wire.Session) > 256 || strings.TrimSpace(wire.Session) == "" || strings.ContainsFunc(wire.Session, unicode.IsControl) ||
		!validHookBool(wire.StartupReady) || !validHookBool(wire.Idle) || !validHookBool(wire.Aborted) {
		return Hook{}, false
	}
	hook := Hook{Kind: wire.Event, Session: wire.Session, Model: concreteHookModel(wire.Model)}
	switch wire.Event {
	case HookSessionStart:
		hook.Transition, hook.StartupReady = decodeHookStart(wire.Reason, wire.StartupReady.Kind() == 't')
		hook.SourcePath = wire.SessionFile
	case HookSessionShutdown:
		hook.Transition = HookEnded
	case HookBeforeAgent:
		hook.Activity = HookTurnStarted
		if wire.Prompt != nil {
			hook.Prompt = *wire.Prompt
		}
	case HookAgentSettled:
		hook.Activity = HookTurnEnded
		hook.Turn = &HookTurn{Interrupted: wire.Aborted.Kind() == 't'}
		if !hook.Turn.Interrupted {
			hook.SourcePath = wire.SessionFile
			hook.Turn.Final = decodeHookFinal(wire.FinalText, wire.FinalTextSize)
		}
	case HookPromptStart:
		hook.Activity = HookInputPrompt
		hook.InitialPrompt = wire.StartupReady.Kind() == 't'
	case HookPromptEnd:
		hook.Activity = HookToolEnded
		if wire.Idle.Kind() == 't' {
			hook.Activity = HookTurnEnded
		}
	case HookModelSelect:
	default:
		return Hook{}, false
	}
	return hook, true
}

func validHookBool(value jsontext.Value) bool {
	return value == nil || value.Kind() == 't' || value.Kind() == 'f'
}

func decodeHookStart(reason *string, ready bool) (HookTransition, bool) {
	if reason != nil {
		switch *reason {
		case "resume":
			return HookResumed, false
		case "new":
			return HookCleared, false
		case "fork":
			return HookForked, false
		case "startup":
			return HookStarted, ready
		}
	}
	return HookStarted, false
}

func concreteHookModel(value *string) string {
	if value == nil {
		return ""
	}
	model := strings.TrimSpace(*value)
	switch strings.ToLower(model) {
	case "unknown", "auto", "default":
		return ""
	}
	if !usage.ValidModel(model) {
		return ""
	}
	return model
}

func decodeHookFinal(text *string, original *uint64) *core.HookFinalText {
	if text == nil || *text == "" {
		return nil
	}
	size := len(*text)
	if original != nil && core.ValidJSSafeInteger(*original) && size <= hookFinalLimit &&
		(*original == uint64(size) || *original > uint64(size) && size >= hookFinalLimit-3) {
		return &core.HookFinalText{Text: *text, OriginalBytes: *original}
	}
	end := min(size, hookFinalLimit)
	for end < size && !utf8.RuneStart((*text)[end]) {
		end--
	}
	return &core.HookFinalText{Text: (*text)[:end], OriginalBytes: uint64(size)}
}
