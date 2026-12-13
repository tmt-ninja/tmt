package agy

import (
	"bytes"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"math"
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
	invocation, initialSteps         *uint64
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
		// Named payload only. The legacy positional encoding ends above.
		{"initialNumSteps", &event.initialSteps},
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
			if err != nil || i >= len(fields)-1 || !readDigestHookField(value, fields[i].target) {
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
	Named        bool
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
		Named: event.event != nil, Session: event.conversationID, Model: concreteModel(event.modelName),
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
		if json.Unmarshal(event.final, &answer) == nil {
			capture.Final = stopFinalText(answer)
		}
	}
	return capture, true
}

func stopFinalText(answer string) *core.HookFinalText {
	if answer == "" {
		return nil
	}
	end := min(len(answer), finalTextLimit)
	for end < len(answer) && !utf8.RuneStart(answer[end]) {
		end--
	}
	return &core.HookFinalText{Text: answer[:end], OriginalBytes: uint64(len(answer))}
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

// HookEventName is native agy.rs hook_event_name: the bounded payload's
// hookEventName, read from any JSON object without admitting the event.
func HookEventName(input []byte) string {
	if len(input) > digestHookInputLimit {
		return ""
	}
	var envelope struct {
		Event jsontext.Value `json:"hookEventName"`
	}
	var name string
	if json.Unmarshal(input, &envelope, jsontext.AllowDuplicateNames(true)) != nil ||
		json.Unmarshal(envelope.Event, &name) != nil {
		return ""
	}
	return name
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
	case event.isPreInvocation() && event.invocationOrdinal() == 1:
		transition = StartupResumed
	default:
		return Startup{}, false
	}
	return Startup{Session: event.conversationID, Model: concreteModel(event.modelName), Transition: transition}, true
}

// PreInvocation identifies a first turn start or a later tool completion.
type PreInvocation struct {
	Session     string
	Invocation  uint64
	Model       *string
	Prompt      *string
	QueuedInput *string
}

// invocationOrdinal converts agy-customizations/docs/hooks.md's zero-based
// model call to the one-based ordinal used by the rest of Core. The legacy
// shape has no initialNumSteps and starts at one. Zero is unambiguous even
// if the provider omitted a zero step count.
func (p *mainHookPayload) invocationOrdinal() uint64 {
	n := *p.invocation
	if n == 0 || p.initialSteps != nil {
		return n + 1
	}
	return n
}

// A later lastUserInput is only a candidate until storage proves a queued match.
func DecodePreInvocation(input []byte) (PreInvocation, bool) {
	event := decodeMainPayload(input)
	if event == nil || !event.isPreInvocation() {
		return PreInvocation{}, false
	}
	invocation := PreInvocation{Session: event.conversationID, Invocation: event.invocationOrdinal(), Model: concreteModel(event.modelName)}
	if event.userInput != nil && *event.userInput != "" {
		if invocation.Invocation == 1 {
			invocation.Prompt = event.userInput
		} else if len(*event.userInput) <= 64*1024 {
			invocation.QueuedInput = event.userInput
		}
	}
	return invocation, true
}

func (p *mainHookPayload) isPreInvocation() bool {
	return p.isStartupShape() && (p.event == nil || *p.event == "PreInvocation") && p.invocation != nil &&
		(p.initialSteps == nil || *p.invocation < math.MaxUint64)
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

// ToolActivity is a bounded main provider tool callback. A question form
// carries native tool-use correlation separately from the public form shape.
type ToolActivity struct {
	Session   string
	Model     *string
	Form      *core.ProviderForm
	ToolUseID *string
}

// DecodeToolActivity follows native decode_activity and decode_agy. The
// setup matcher selects ask_question, but PostToolUse itself uses presence.
func DecodeToolActivity(input []byte) (ToolActivity, bool) {
	event := decodeMainPayload(input)
	if event == nil || event.event == nil || !event.tool {
		return ToolActivity{}, false
	}
	observation := ToolActivity{Session: event.conversationID, Model: concreteModel(event.modelName)}
	switch *event.event {
	case "PostToolUse":
		return observation, true
	case "PreToolUse":
		observation.Form, observation.ToolUseID = decodeQuestionTool(input)
		if observation.Form != nil {
			return observation, true
		}
	}
	return ToolActivity{}, false
}

func decodeQuestionTool(input []byte) (*core.ProviderForm, *string) {
	var envelope struct {
		Tool map[string]jsontext.Value `json:"toolCall"`
	}
	// The outer main parser refuses duplicate known fields. Native's inner
	// serde Value uses the last occurrence of a question/tool argument.
	dups := jsontext.AllowDuplicateNames(true)
	if json.Unmarshal(input, &envelope, dups) != nil {
		return nil, nil
	}
	var name string
	if json.Unmarshal(envelope.Tool["name"], &name) != nil || name != "ask_question" {
		return nil, nil
	}
	var args struct {
		Questions []jsontext.Value `json:"questions"`
	}
	if json.Unmarshal(envelope.Tool["args"], &args, dups) != nil || len(args.Questions) == 0 {
		return nil, nil
	}
	form := &core.ProviderForm{Kind: core.FormQuestion, Truncated: len(args.Questions) > 4}
	for _, raw := range args.Questions[:min(4, len(args.Questions))] {
		var question map[string]jsontext.Value
		if json.Unmarshal(raw, &question, dups) != nil {
			return nil, nil
		}
		row, ok := decodeToolQuestion(question, &form.Truncated)
		if !ok {
			return nil, nil
		}
		form.Questions = append(form.Questions, row)
	}
	var toolID string
	if json.Unmarshal(envelope.Tool["id"], &toolID) == nil && toolID != "" && len(toolID) <= 256 {
		return form, &toolID
	}
	return form, nil
}

func decodeToolQuestion(question map[string]jsontext.Value, truncated *bool) (core.FormQuestionRow, bool) {
	var text string
	var offered []jsontext.Value
	if question["question"].Kind() != '"' || json.Unmarshal(question["question"], &text) != nil ||
		question["options"].Kind() != '[' || json.Unmarshal(question["options"], &offered, jsontext.AllowDuplicateNames(true)) != nil {
		return core.FormQuestionRow{}, false
	}
	row := core.FormQuestionRow{
		Text: boundFormText(text, 2048, truncated), Choice: core.FormSingle,
		Options: make([]core.FormOption, 0, min(8, len(offered))), FreeText: true,
	}
	if question["is_multi_select"].Kind() == 't' {
		row.Choice = core.FormMultiple
	}
	*truncated = *truncated || len(offered) > 8
	for _, value := range offered[:min(8, len(offered))] {
		var label string
		if value.Kind() != '"' || json.Unmarshal(value, &label) != nil {
			return core.FormQuestionRow{}, false
		}
		row.Options = append(row.Options, core.FormOption{Label: boundFormText(label, 256, truncated)})
	}
	return row, true
}

func boundFormText(text string, limit int, truncated *bool) string {
	if len(text) <= limit {
		return text
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	*truncated = true
	return text[:limit]
}
