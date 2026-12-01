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

type stopHookPayload struct {
	conversationID                   string
	parent, termination, event       *string
	transcript, legacyTranscript     *string
	invocation                       *uint64
	idle                             *bool
	battle, continuation, final      jsontext.Value
	tool, model, thinking, execution digestFieldPresent
}

type digestFieldPresent bool

// parseStopHookPayload mirrors the native serde struct's named and indexed
// fields. Unknown object fields are ignored, but each known field occurs at
// most once. Presence-only values are recorded even when explicitly null.
func parseStopHookPayload(input []byte, event *stopHookPayload) bool {
	var userInput *string
	fields := [...]struct {
		name   string
		target any
	}{
		{"conversationId", &event.conversationID},
		{"modelName", nil},
		{"transcriptPath", &event.transcript},
		{"transcript_path", &event.legacyTranscript},
		{"lastUserInput", &userInput},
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
	case nil:
		// Native serde_json::Value validates strings and accepts arbitrary
		// precision numbers, even when Digest does not use the field.
		return value.IsValid(jsontext.AllowDuplicateNames(true))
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
		Session: event.conversationID, Interrupted: event.isInterrupted(), Continuation: event.isContinuation(),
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

func decodeMainStop(input []byte) *stopHookPayload {
	if len(input) > digestHookInputLimit || !utf8.Valid(input) {
		return nil
	}
	var event stopHookPayload
	if !parseStopHookPayload(input, &event) {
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
	if (event.event != nil && *event.event != "Stop") ||
		(event.termination == nil && !event.execution && event.idle == nil) ||
		event.invocation != nil || event.tool || event.model || event.thinking {
		return nil
	}
	return &event
}

func (p *stopHookPayload) isContinuation() bool { return string(p.continuation) == "true" }

func (p *stopHookPayload) isInterrupted() bool {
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
