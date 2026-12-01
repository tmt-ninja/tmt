package agy

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

const digestHookInputLimit = 64 * 1024
const digestOutputLimit = 32 * 1024
const finalTextLimit = 16 * 1024

type mainHookPayload struct {
	conversationID                   string
	parent, termination, event       *string
	userInput                        *string
	transcript, legacyTranscript     *string
	invocation                       *uint64
	idle                             *bool
	battle, continuation, final      jsontext.Value
	modelName                        jsontext.Value
	tool, model, thinking, execution digestFieldPresent
}

type digestFieldPresent bool

// parseMainHookPayload mirrors the native serde struct's named and indexed
// fields. Unknown object fields are ignored, but each known field occurs at
// most once. Presence-only values are recorded even when explicitly null.
func parseMainHookPayload(input []byte, event *mainHookPayload) bool {
	fields := [...]struct {
		name   string
		target any
	}{
		{"conversationId", &event.conversationID},
		{"modelName", &event.modelName},
		{"transcriptPath", &event.transcript},
		{"transcript_path", &event.legacyTranscript},
		{"lastUserInput", &event.userInput},
		{"parentConversationId", &event.parent},
		{"isBattleMode", &event.battle},
		{"invocationNum", &event.invocation},
		{"terminationReason", &event.termination},
		{"finalModelOutput", &event.final},
		{"toolCall", &event.tool},
		{"modelOutput", &event.model},
		{"modelThinking", &event.thinking},
		{"executionNum", &event.execution},
		{"hookEventName", &event.event},
		{"fullyIdle", &event.idle},
		{"continuationActive", &event.continuation},
	}
	decoder := jsontext.NewDecoder(bytes.NewReader(input), jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))
	start, err := decoder.ReadToken()
	if err != nil {
		return false
	}
	switch start.Kind() {
	case '{':
		indices := make(map[string]int, len(fields))
		for i, field := range fields {
			indices[field.name] = i
		}
		var seen [len(fields)]bool
		for decoder.PeekKind() != '}' {
			name, err := decoder.ReadToken()
			if err != nil || name.Kind() != '"' {
				return false
			}
			index, known := indices[name.String()]
			value, err := decoder.ReadValue()
			if err != nil {
				return false
			}
			if known {
				if seen[index] || !readDigestHookField(value, fields[index].target) {
					return false
				}
				seen[index] = true
			}
		}
	case '[':
		for i := 0; decoder.PeekKind() != ']'; i++ {
			value, err := decoder.ReadValue()
			if err != nil || i >= len(fields) || !readDigestHookField(value, fields[i].target) {
				return false
			}
		}
	default:
		return false
	}
	if _, err := decoder.ReadToken(); err != nil {
		return false
	}
	_, err = decoder.ReadToken()
	return err == io.EOF
}

func readDigestHookField(value jsontext.Value, target any) bool {
	switch out := target.(type) {
	case *digestFieldPresent:
		*out = true
		return true
	case *jsontext.Value:
		if !value.IsValid(jsontext.AllowDuplicateNames(true)) {
			return false
		}
		*out = value.Clone()
		return true
	default:
		return json.Unmarshal(value, target) == nil
	}
}

// DigestHookSession recognizes the bounded main Stop accepted by native
// drivers/agy.rs::decode_digest_turn. It selects no binding and grants no
// permission to capture, claim or deliver.
func DigestHookSession(input []byte) string {
	event := decodeMainStop(input)
	if event == nil || event.isContinuation() || event.isInterrupted() || (event.idle != nil && !*event.idle) {
		return ""
	}
	return event.conversationID
}

// StopCapture is the decoded main Stop and its optional capture coordinates.
// Transcript is an opaque payload value and does not authorize a file read.
type StopCapture struct {
	Session      string
	Model        *string
	Interrupted  bool
	Continuation bool
	Final        *core.HookFinalText
	Transcript   *string
}

// DecodeStopCapture follows native drivers/agy.rs::decode_turn and the Stop
// arm of decode_activity, including interrupted and continued turns.
func DecodeStopCapture(input []byte) (StopCapture, bool) {
	event := decodeMainStop(input)
	if event == nil {
		return StopCapture{}, false
	}
	capture := StopCapture{
		Session: event.conversationID, Model: concreteModel(event.modelName),
		Interrupted: event.isInterrupted(), Continuation: event.isContinuation(),
	}
	if capture.Interrupted {
		return capture, true
	}
	capture.Transcript = event.transcript
	if capture.Transcript == nil {
		capture.Transcript = event.legacyTranscript
	}
	if event.final.Kind() == '"' {
		var answer string
		if json.Unmarshal(event.final, &answer) == nil && answer != "" {
			end := min(len(answer), finalTextLimit)
			for end < len(answer) && !utf8.RuneStart(answer[end]) {
				end--
			}
			capture.Final = &core.HookFinalText{Text: answer[:end], OriginalBytes: uint64(len(answer))}
		}
	}
	return capture, true
}

func decodeMainStop(input []byte) *mainHookPayload {
	event := decodeMainPayload(input)
	if event == nil || (event.event != nil && *event.event != "Stop") ||
		(event.termination == nil && !event.execution && event.idle == nil) ||
		event.invocation != nil || event.tool || event.model || event.thinking {
		return nil
	}
	return event
}

func decodeMainPayload(input []byte) *mainHookPayload {
	if len(input) > digestHookInputLimit || !utf8.Valid(input) {
		return nil
	}
	var event mainHookPayload
	if !parseMainHookPayload(input, &event) {
		return nil
	}
	session := event.conversationID
	if len(session) > 256 || strings.TrimSpace(session) == "" || strings.ContainsFunc(session, unicode.IsControl) {
		return nil
	}
	if (len(event.battle) != 0 && string(event.battle) != "false") ||
		(event.parent != nil && *event.parent != "") {
		return nil
	}
	return &event
}

// StartupTransition distinguishes a SessionStart from the first invocation
// of a resumed conversation. The latter remains a prompt at CLI dispatch.
type StartupTransition string

const (
	StartupStarted StartupTransition = "started"
	StartupResumed StartupTransition = "resumed"
)

type Startup struct {
	Session    string
	Model      *string
	Transition StartupTransition
}

// DecodeStartup follows native drivers/agy.rs::decode_hook. Presence-only
// execution, tool, output and thinking fields exclude either startup shape.
func DecodeStartup(input []byte) (Startup, bool) {
	event := decodeMainPayload(input)
	if event == nil || !event.isStartupShape() {
		return Startup{}, false
	}
	var transition StartupTransition
	switch {
	case event.invocation == nil && (event.event == nil || *event.event == "SessionStart"):
		transition = StartupStarted
	case event.isPreInvocation() && *event.invocation == 1:
		transition = StartupResumed
	default:
		return Startup{}, false
	}
	return Startup{Session: event.conversationID, Model: concreteModel(event.modelName), Transition: transition}, true
}

// PreInvocation identifies a first turn start or a later tool completion.
type PreInvocation struct {
	Session    string
	Invocation uint64
	Model      *string
	Prompt     *string
}

// DecodePreInvocation follows native decode_prompt and decode_prompt_text.
// Only the first invocation carries a nonempty prompt.
func DecodePreInvocation(input []byte) (PreInvocation, bool) {
	event := decodeMainPayload(input)
	if event == nil || !event.isPreInvocation() {
		return PreInvocation{}, false
	}
	invocation := PreInvocation{Session: event.conversationID, Invocation: *event.invocation, Model: concreteModel(event.modelName)}
	if invocation.Invocation == 1 && event.userInput != nil && *event.userInput != "" {
		invocation.Prompt = event.userInput
	}
	return invocation, true
}

func (p *mainHookPayload) isPreInvocation() bool {
	return p.isStartupShape() && (p.event == nil || *p.event == "PreInvocation") && p.invocation != nil && *p.invocation >= 1
}

func (p *mainHookPayload) isStartupShape() bool {
	if p.tool || p.model || p.thinking || p.execution {
		return false
	}
	return p.termination == nil && p.idle == nil
}

func concreteModel(value jsontext.Value) *string {
	if value.Kind() != '"' {
		return nil
	}
	var raw string
	if json.Unmarshal(value, &raw) != nil {
		return nil
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "auto") {
		return nil
	}
	if validConcreteModel(raw) {
		return &raw
	}
	family, _, hasSpace := strings.Cut(raw, " ")
	if !hasSpace || !(strings.EqualFold(family, "Gemini") || strings.EqualFold(family, "Claude")) ||
		strings.ContainsFunc(raw, func(c rune) bool { return !asciiAlphanumeric(c) && !strings.ContainsRune(" ._()-", c) }) {
		return nil
	}
	words := strings.FieldsFunc(raw, func(c rune) bool { return c == ' ' || c == '(' || c == ')' })
	slug := strings.ToLower(strings.Join(words, "-"))
	if validConcreteModel(slug) {
		return &slug
	}
	return nil
}

func validConcreteModel(model string) bool {
	return len(model) > 0 && len(model) <= 128 && model[0] != '-' &&
		!strings.ContainsFunc(model, func(c rune) bool {
			return !asciiAlphanumeric(c) && !strings.ContainsRune("-._:/[]@", c)
		})
}

func asciiAlphanumeric(c rune) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

func (p *mainHookPayload) isContinuation() bool { return string(p.continuation) == "true" }

func (p *mainHookPayload) isInterrupted() bool {
	return p.termination != nil && *p.termination == "USER_CANCELED"
}

// EncodeDigestTurn returns native Antigravity's bounded continue decision.
func EncodeDigestTurn(reason string) []byte {
	if len(reason) == 0 || len(reason) > digestOutputLimit || !utf8.ValidString(reason) {
		return nil
	}
	data, err := json.Marshal(struct {
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
	}{Decision: "continue", Reason: reason})
	if err != nil {
		return nil
	}
	return data
}
