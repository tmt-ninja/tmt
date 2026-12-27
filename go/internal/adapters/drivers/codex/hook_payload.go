package codex

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const hookInputLimit = 64 * 1024

type HookTransition string

const (
	HookStarted   HookTransition = "started"
	HookResumed   HookTransition = "resumed"
	HookCleared   HookTransition = "cleared"
	HookCompacted HookTransition = "compacted"
	HookForked    HookTransition = "forked"
	HookEnded     HookTransition = "ended"
)

type LifecycleHook struct {
	Session    string
	Transition HookTransition
	Model      *string
}

type hookLifecycleEnvelope struct {
	Event      string  `json:"hook_event_name"`
	Session    string  `json:"session_id"`
	Source     *string `json:"source"`
	Model      *string `json:"model"`
	Transcript *string `json:"transcript_path"`
}

// DecodeLifecycleHook accepts the native SessionStart and SessionEnd envelopes.
// The caller still has to establish process ownership and exact session scope.
func DecodeLifecycleHook(input []byte) (LifecycleHook, bool) {
	var wire hookLifecycleEnvelope
	if !decodeHookPayload(input, &wire) || !validHookSession(wire.Session) {
		return LifecycleHook{}, false
	}
	if wire.Event == "SessionEnd" {
		return LifecycleHook{Session: wire.Session, Transition: HookEnded, Model: wire.Model}, true
	}
	if wire.Event != "SessionStart" || wire.Source == nil {
		return LifecycleHook{}, false
	}
	var transition HookTransition
	switch *wire.Source {
	case "startup":
		transition = HookStarted
	case "resume":
		transition = HookResumed
	case "clear":
		transition = HookCleared
	case "compact":
		transition = HookCompacted
	case "fork":
		transition = HookForked
	default:
		return LifecycleHook{}, false
	}
	return LifecycleHook{Session: wire.Session, Transition: transition, Model: wire.Model}, true
}

type HookActivity uint8

const (
	HookTurnStarted HookActivity = iota + 1
	HookTurnEnded
	HookContinuationEnded
)

type ActivityHook struct {
	Session     string
	Turn        string
	Kind        HookActivity
	Model       string
	Interrupted bool
	Final       *core.HookFinalText
	Prompt      *string
	// Transcript is a Stop's or a prompt's transcript_path, read only by the
	// consented usage follow-up and the prompt's own usage reading.
	Transcript *string
}

// DecodeTurnlessStop is native decode_turn (drivers/codex.rs:101-130) for the
// Stop decode_activity does not admit: one that names no turn. It carries
// the session and the transcript path only; native keeps its consented usage
// follow-up and nothing else (provider_hook_command.rs:513-521, :556-560).
func DecodeTurnlessStop(input []byte) (session string, transcript *string, ok bool) {
	var wire struct {
		Event   string         `json:"hook_event_name"`
		Session string         `json:"session_id"`
		Turn    jsontext.Value `json:"turn_id"`
		Source  jsontext.Value `json:"transcript_path"`
	}
	if !decodeHookPayload(input, &wire) || wire.Event != "Stop" || !validHookSession(wire.Session) ||
		len(wire.Turn) != 0 && string(wire.Turn) != "null" {
		return "", nil, false
	}
	var source string
	if len(wire.Source) != 0 && json.Unmarshal(wire.Source, &source) == nil && source != "" {
		transcript = &source
	}
	return wire.Session, transcript, true
}

// DecodeIndependentPrompt follows native decode_prompt independently of
// decode_activity: a valid session can ask for context without a turn ID.
func DecodeIndependentPrompt(input []byte) (ActivityHook, bool) {
	var wire struct {
		Event   string `json:"hook_event_name"`
		Session string `json:"session_id"`
	}
	if !decodeHookPayload(input, &wire) || wire.Event != "UserPromptSubmit" || !validHookSession(wire.Session) {
		return ActivityHook{}, false
	}
	if event, ok := DecodeActivityHook(input); ok {
		return event, true
	}
	return ActivityHook{Session: wire.Session, Kind: HookTurnStarted}, true
}

// DecodeActivityHook requires Codex's exact turn identifier. A subagent
// interrupt cannot end the main turn, and subagent models are never learned.
func DecodeActivityHook(input []byte) (ActivityHook, bool) {
	var wire struct {
		Event        string         `json:"hook_event_name"`
		Session      string         `json:"session_id"`
		Turn         string         `json:"turn_id"`
		Notification *string        `json:"notification_type"`
		Active       jsontext.Value `json:"stop_hook_active"`
		AgentID      jsontext.Value `json:"agent_id"`
		AgentType    jsontext.Value `json:"agent_type"`
		Model        jsontext.Value `json:"model"`
		Answer       jsontext.Value `json:"last_assistant_message"`
		Prompt       jsontext.Value `json:"prompt"`
		Source       jsontext.Value `json:"transcript_path"`
	}
	if !decodeHookPayload(input, &wire) || !validHookSession(wire.Session) || !validHookSession(wire.Turn) {
		return ActivityHook{}, false
	}
	active := string(wire.Active)
	if active != "" && active != "false" && active != "true" {
		return ActivityHook{}, false
	}
	subagent := len(wire.AgentID) != 0 || len(wire.AgentType) != 0
	event := ActivityHook{Session: wire.Session, Turn: wire.Turn}
	transcript := func() *string {
		var source string
		if len(wire.Source) != 0 && json.Unmarshal(wire.Source, &source) == nil && source != "" {
			return &source
		}
		return nil
	}
	switch wire.Event {
	case "UserPromptSubmit":
		event.Kind = HookTurnStarted
		var prompt string
		if len(wire.Prompt) != 0 && json.Unmarshal(wire.Prompt, &prompt) == nil && prompt != "" {
			event.Prompt = &prompt
		}
		event.Transcript = transcript()
	case "Stop":
		event.Kind = HookTurnEnded
		if active == "true" {
			event.Kind = HookContinuationEnded
		}
		var answer string
		if len(wire.Answer) != 0 && json.Unmarshal(wire.Answer, &answer) == nil && answer != "" {
			event.Final = FinalText(answer)
		}
		event.Transcript = transcript()
	case "Interrupt":
		if subagent {
			return ActivityHook{}, false
		}
		event.Kind = HookTurnEnded
		event.Interrupted = true
	default:
		return ActivityHook{}, false
	}
	var model string
	if !subagent && len(wire.Model) != 0 && json.Unmarshal(wire.Model, &model) == nil && validHookModel(model) {
		event.Model = model
	}
	return event, true
}

// DigestHookSession returns the opaque session only for a documented Stop
// which isn't already continuing an earlier blocked Stop.
func DigestHookSession(input []byte) string {
	var wire struct {
		Event   string         `json:"hook_event_name"`
		Session string         `json:"session_id"`
		Turn    string         `json:"turn_id"`
		Active  jsontext.Value `json:"stop_hook_active"`
	}
	if !decodeHookPayload(input, &wire) || wire.Event != "Stop" || string(wire.Active) != "false" ||
		!validHookSession(wire.Session) || !validHookSession(wire.Turn) {
		return ""
	}
	return wire.Session
}

// IsChannelAdmissionPromptOrTurnEnd follows channel_hooks::admission_session.
// A prompt needs the common prompt envelope. A terminal callback needs the
// provider envelope used by native decode_turn, which does not require turn_id.
func IsChannelAdmissionPromptOrTurnEnd(input []byte) bool {
	if _, ok := DecodeIndependentPrompt(input); ok {
		return true
	}
	var wire hookLifecycleEnvelope
	return decodeHookPayload(input, &wire) && validHookSession(wire.Session) &&
		(wire.Event == "Stop" || wire.Event == "Interrupt")
}

// IsPromptOrTurnEndHook recognizes native prompt admission and the named
// turn ends for which native suppresses malformed-payload diagnostics.
func IsPromptOrTurnEndHook(input []byte) bool {
	var wire struct {
		Event   string `json:"hook_event_name"`
		Session string `json:"session_id"`
	}
	if !decodeHookPayload(input, &wire) {
		return false
	}
	switch wire.Event {
	case "Stop", "Interrupt":
		return true
	case "UserPromptSubmit":
		return validHookSession(wire.Session)
	default:
		return false
	}
}

func decodeHookPayload(input []byte, wire any) bool {
	return len(input) <= hookInputLimit && json.Unmarshal(input, wire) == nil
}

func validHookSession(value string) bool {
	return len(value) <= 256 && strings.TrimSpace(value) != "" && !strings.ContainsFunc(value, unicode.IsControl)
}

func validHookModel(value string) bool {
	if len(value) == 0 || len(value) > 128 || value[0] == '-' {
		return false
	}
	for _, ch := range []byte(value) {
		if !(ch >= '0' && ch <= '9' || ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || strings.ContainsRune("-._:/[]@", rune(ch))) {
			return false
		}
	}
	return true
}

// FinalText applies the same byte limit to a Stop hook and a runner.
func FinalText(answer string) *core.HookFinalText {
	if answer == "" {
		return nil
	}
	end := min(16*1024, len(answer))
	for end < len(answer) && !utf8.RuneStart(answer[end]) {
		end--
	}
	return &core.HookFinalText{Text: answer[:end], OriginalBytes: uint64(len(answer))}
}
