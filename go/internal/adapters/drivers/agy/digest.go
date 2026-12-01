package agy

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

const digestHookInputLimit = 64 * 1024
const digestOutputLimit = 32 * 1024

type digestHookPayload struct {
	conversationID                   string
	parent, termination, event       *string
	invocation                       *uint64
	idle                             *bool
	battle, continuation             jsontext.Value
	tool, model, thinking, execution digestFieldPresent
}

type digestFieldPresent bool

// parseDigestHookPayload mirrors the native serde struct's named and indexed
// fields. Unknown object fields are ignored, but each known field occurs at
// most once. Presence-only values are recorded even when explicitly null.
func parseDigestHookPayload(input []byte, event *digestHookPayload) bool {
	var transcript, legacyTranscript, userInput *string
	fields := [...]struct {
		name   string
		target any
	}{
		{"conversationId", &event.conversationID},
		{"modelName", nil},
		{"transcriptPath", &transcript},
		{"transcript_path", &legacyTranscript},
		{"lastUserInput", &userInput},
		{"parentConversationId", &event.parent},
		{"isBattleMode", &event.battle},
		{"invocationNum", &event.invocation},
		{"terminationReason", &event.termination},
		{"finalModelOutput", nil},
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
	if len(input) > digestHookInputLimit || !utf8.Valid(input) {
		return ""
	}
	var event digestHookPayload
	if !parseDigestHookPayload(input, &event) {
		return ""
	}
	session := event.conversationID
	if len(session) > 256 || strings.TrimSpace(session) == "" || strings.ContainsFunc(session, unicode.IsControl) {
		return ""
	}
	if (len(event.battle) != 0 && string(event.battle) != "false") ||
		(event.parent != nil && *event.parent != "") {
		return ""
	}
	if (event.event != nil && *event.event != "Stop") ||
		(event.termination == nil && !event.execution && event.idle == nil) ||
		event.invocation != nil || event.tool || event.model || event.thinking {
		return ""
	}
	if string(event.continuation) == "true" || (event.termination != nil && *event.termination == "USER_CANCELED") ||
		(event.idle != nil && !*event.idle) {
		return ""
	}
	return session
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
