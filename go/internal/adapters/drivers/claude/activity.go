package claude

import (
	"bytes"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native runtime/provider_form.rs bounds.
const (
	formMaxQuestions = 4
	formMaxOptions   = 8
	formMaxText      = 2048
	formMaxLabel     = 256
	formMaxPlan      = 64 * 1024
)

// Activity is a main-session Claude event that is neither a turn start nor a
// turn end: an approval prompt the session now waits on, with the form it
// shows when the payload carries one, an idle notification or a finished tool.
type Activity struct {
	Session   string
	Kind      ports.ClaudeActivityKind
	Form      *core.ProviderForm
	ToolUseID *string
}

// DecodeActivity is native hook_protocol.rs decode_activity for Claude's
// uncorrelated events (:152-175) with drivers/claude.rs decode_form: a
// Notification of a permission prompt, or a PreToolUse or PermissionRequest
// that carries a form, is an approval prompt; PostToolUse and
// PostToolUseFailure are a finished tool. A subagent's event is none.
func DecodeActivity(payload []byte) (Activity, bool) {
	if len(payload) > hookInputLimit || !utf8.Valid(payload) || repeatsActivityField(payload) {
		return Activity{}, false
	}
	var event map[string]jsontext.Value
	if jsonv2.Unmarshal(payload, &event, jsontext.AllowDuplicateNames(true)) != nil {
		return Activity{}, false
	}
	text := func(raw jsontext.Value) (string, bool) {
		var value string
		return value, raw.Kind() == '"' && jsonv2.Unmarshal(raw, &value) == nil
	}
	// Option<String>: absent, null or a string.
	optional := func(raw jsontext.Value) (string, bool) {
		if raw.Kind() == 0 || raw.Kind() == 'n' {
			return "", true
		}
		return text(raw)
	}
	name, named := text(event["hook_event_name"])
	session, known := text(event["session_id"])
	notification, valid := optional(event["notification_type"])
	if _, turn := optional(event["turn_id"]); !named || !known || !valid || !turn || len(session) > 256 ||
		strings.TrimSpace(session) == "" || strings.ContainsFunc(session, unicode.IsControl) {
		return Activity{}, false
	}
	// Present, an explicit null included.
	_, agentID := event["agent_id"]
	_, agentType := event["agent_type"]
	subagent := agentID || agentType
	activity := Activity{Session: session}
	switch name {
	case "Notification":
		if !subagent && notification == "idle_prompt" {
			activity.Kind = ports.ClaudeIdlePrompt
			return activity, true
		}
		if subagent || notification != "permission_prompt" {
			return Activity{}, false
		}
		activity.Kind = ports.ClaudeApprovalPrompt
	case "PreToolUse", "PermissionRequest":
		if activity.Form, activity.ToolUseID = DecodeForm(payload); activity.Form == nil {
			return Activity{}, false
		}
		activity.Kind = ports.ClaudeApprovalPrompt
	case "PostToolUse", "PostToolUseFailure":
		if subagent {
			return Activity{}, false
		}
		activity.Kind = ports.ClaudeToolFinished
	default:
		return Activity{}, false
	}
	return activity, true
}

// repeatsActivityField reports a repeated envelope field: native's typed
// decoder refuses one, while its form reader keeps the last value.
func repeatsActivityField(payload []byte) bool {
	decoder := jsontext.NewDecoder(bytes.NewReader(payload), jsontext.AllowDuplicateNames(true))
	if token, err := decoder.ReadToken(); err != nil || token.Kind() != '{' {
		return false
	}
	seen := map[string]bool{}
	for decoder.PeekKind() == '"' {
		name, err := decoder.ReadToken()
		if err != nil {
			return false
		}
		switch field := name.String(); field {
		case "hook_event_name", "session_id", "turn_id", "notification_type", "agent_id", "agent_type", "model", "stop_hook_active":
			if seen[field] {
				return true
			}
			seen[field] = true
		}
		if decoder.SkipValue() != nil {
			return false
		}
	}
	return false
}

// DecodeForm is native provider_form.rs decode_claude (:115-181): the
// question, plan approval or permission form a main-session Claude waits on,
// and the provider's own tool call it belongs to when one is named. A
// subagent's form, another tool or a malformed payload is none. Claude asks
// permission for its own form tools too; that is the form PreToolUse already
// reported, not a second one.
func DecodeForm(payload []byte) (*core.ProviderForm, *string) {
	if len(payload) > hookInputLimit {
		return nil, nil
	}
	dups := jsontext.AllowDuplicateNames(true)
	var event map[string]jsontext.Value
	if jsonv2.Unmarshal(payload, &event, dups) != nil {
		return nil, nil
	}
	if _, subagent := event["agent_id"]; subagent {
		return nil, nil
	}
	if _, subagent := event["agent_type"]; subagent {
		return nil, nil
	}
	text := func(raw jsontext.Value) (string, bool) {
		var value string
		return value, raw.Kind() == '"' && jsonv2.Unmarshal(raw, &value) == nil
	}
	tool, named := text(event["tool_name"])
	name, known := text(event["hook_event_name"])
	if !named || !known {
		return nil, nil
	}
	var toolUse *string
	if id, ok := text(event["tool_use_id"]); ok && id != "" && len(id) <= formMaxLabel {
		toolUse = &id
	}
	var input map[string]jsontext.Value
	if event["tool_input"].Kind() == '{' && jsonv2.Unmarshal(event["tool_input"], &input, dups) != nil {
		return nil, nil
	}
	form := &core.ProviderForm{}
	switch {
	case name == "PreToolUse" && tool == "AskUserQuestion":
		var asked []jsontext.Value
		if input["questions"].Kind() != '[' || jsonv2.Unmarshal(input["questions"], &asked, dups) != nil {
			return nil, nil
		}
		form.Kind, form.Truncated = core.FormQuestion, len(asked) > formMaxQuestions
		for _, raw := range asked[:min(formMaxQuestions, len(asked))] {
			question, ok := decodeFormQuestion(raw, &form.Truncated)
			if !ok {
				return nil, nil
			}
			form.Questions = append(form.Questions, question)
		}
		if len(form.Questions) == 0 {
			return nil, nil
		}
	case name == "PreToolUse" && tool == "ExitPlanMode":
		plan, ok := text(input["plan"])
		if !ok {
			return nil, nil
		}
		plan = boundFormText(plan, formMaxPlan, &form.Truncated)
		form.Kind, form.Plan = core.FormPlanApproval, &plan
	case name == "PermissionRequest" && tool != "AskUserQuestion" && tool != "ExitPlanMode":
		form.Kind = core.FormPermission
		toolName := boundFormText(tool, formMaxLabel, &form.Truncated)
		form.Tool = &core.FormTool{Name: toolName, Summary: boundFormText(formToolSummary(event["tool_input"]), formMaxText, &form.Truncated)}
	default:
		return nil, nil
	}
	return form, toolUse
}

func decodeFormQuestion(raw jsontext.Value, truncated *bool) (core.FormQuestionRow, bool) {
	dups := jsontext.AllowDuplicateNames(true)
	var question map[string]jsontext.Value
	if raw.Kind() == '{' && jsonv2.Unmarshal(raw, &question, dups) != nil {
		return core.FormQuestionRow{}, false
	}
	text := func(raw jsontext.Value) (string, bool) {
		var value string
		return value, raw.Kind() == '"' && jsonv2.Unmarshal(raw, &value) == nil
	}
	var offered []jsontext.Value
	if question["options"].Kind() != '[' || jsonv2.Unmarshal(question["options"], &offered, dups) != nil {
		return core.FormQuestionRow{}, false
	}
	*truncated = *truncated || len(offered) > formMaxOptions
	// Claude always offers its own "Other" answer, which takes text.
	row := core.FormQuestionRow{Choice: core.FormSingle, Options: make([]core.FormOption, 0, min(formMaxOptions, len(offered))), FreeText: true}
	for _, value := range offered[:min(formMaxOptions, len(offered))] {
		var option map[string]jsontext.Value
		if value.Kind() == '{' && jsonv2.Unmarshal(value, &option, dups) != nil {
			return core.FormQuestionRow{}, false
		}
		label, ok := text(option["label"])
		if !ok {
			return core.FormQuestionRow{}, false
		}
		next := core.FormOption{Label: boundFormText(label, formMaxLabel, truncated)}
		if description, ok := text(option["description"]); ok && description != "" {
			description = boundFormText(description, formMaxText, truncated)
			next.Description = &description
		}
		row.Options = append(row.Options, next)
	}
	asked, ok := text(question["question"])
	if !ok {
		return core.FormQuestionRow{}, false
	}
	row.Text = boundFormText(asked, formMaxText, truncated)
	if header, ok := text(question["header"]); ok && header != "" {
		header = boundFormText(header, formMaxLabel, truncated)
		row.Header = &header
	}
	if question["multiSelect"].Kind() == 't' {
		row.Choice = core.FormMultiple
	}
	return row, true
}

// formToolSummary is native's summary of a permission's tool input: nothing
// for none or null, a string itself, anything else as serde_json writes it,
// compact and in the order given.
func formToolSummary(input jsontext.Value) string {
	switch input.Kind() {
	case 0, 'n':
		return ""
	case '"':
		var text string
		if jsonv2.Unmarshal(input, &text) == nil {
			return text
		}
		return ""
	}
	decoder := jsontext.NewDecoder(bytes.NewReader(input), jsontext.AllowDuplicateNames(true))
	value, ok := readSerdeValue(decoder)
	if !ok {
		return ""
	}
	return string(value)
}

// readSerdeValue reads one value and writes it as serde_json's Value does
// under preserve_order: compact, an object's members in the order first
// given, and a repeated member once, at its first position with its last
// value.
func readSerdeValue(decoder *jsontext.Decoder) ([]byte, bool) {
	token, err := decoder.ReadToken()
	if err != nil {
		return nil, false
	}
	switch token.Kind() {
	case '{':
		var names []string
		values := map[string][]byte{}
		for decoder.PeekKind() != '}' {
			name, err := decoder.ReadToken()
			if err != nil {
				return nil, false
			}
			// The token is the decoder's until its next read.
			key := name.String()
			value, ok := readSerdeValue(decoder)
			if !ok {
				return nil, false
			}
			if _, seen := values[key]; !seen {
				names = append(names, key)
			}
			values[key] = value
		}
		if _, err := decoder.ReadToken(); err != nil {
			return nil, false
		}
		out := []byte{'{'}
		for i, name := range names {
			if i != 0 {
				out = append(out, ',')
			}
			label, ok := writeSerdeToken(jsontext.String(name))
			if !ok {
				return nil, false
			}
			out = append(append(append(out, label...), ':'), values[name]...)
		}
		return append(out, '}'), true
	case '[':
		out := []byte{'['}
		for first := true; decoder.PeekKind() != ']'; first = false {
			value, ok := readSerdeValue(decoder)
			if !ok {
				return nil, false
			}
			if !first {
				out = append(out, ',')
			}
			out = append(out, value...)
		}
		if _, err := decoder.ReadToken(); err != nil {
			return nil, false
		}
		return append(out, ']'), true
	}
	return writeSerdeToken(token)
}

func writeSerdeToken(token jsontext.Token) ([]byte, bool) {
	var out bytes.Buffer
	if jsontext.NewEncoder(&out).WriteToken(token) != nil {
		return nil, false
	}
	return bytes.TrimSuffix(out.Bytes(), []byte("\n")), true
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
