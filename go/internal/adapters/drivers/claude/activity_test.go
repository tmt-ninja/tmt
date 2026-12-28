//go:build darwin || linux

package claude

import (
	"fmt"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Native runtime/provider_form.rs a_question_form_keeps_its_choices_and_bounds.
func TestDecodeFormKeepsAQuestionsChoicesAndBounds(t *testing.T) {
	form, toolUse := DecodeForm([]byte(`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"AskUserQuestion","tool_use_id":"toolu_1","tool_input":{"questions":[
		{"question":"Which?","header":"Pick","multiSelect":false,"options":[{"label":"A","description":"first"},{"label":"B"}]},
		{"question":"Which ones?","multiSelect":true,"options":[{"label":"X"},{"label":"Y"}]}]}}`))
	if form == nil || form.Kind != core.FormQuestion || toolUse == nil || *toolUse != "toolu_1" || len(form.Questions) != 2 || form.Truncated {
		t.Fatalf("form = %+v, tool use %v", form, toolUse)
	}
	first, second := form.Questions[0], form.Questions[1]
	if first.Choice != core.FormSingle || first.Header == nil || *first.Header != "Pick" || first.Text != "Which?" ||
		len(first.Options) != 2 || first.Options[0].Description == nil || *first.Options[0].Description != "first" ||
		first.Options[1].Description != nil || second.Choice != core.FormMultiple || second.Header != nil ||
		!first.FreeText || !second.FreeText {
		t.Fatalf("questions = %+v", form.Questions)
	}

	var many []string
	for n := range 10 {
		many = append(many, fmt.Sprintf(`{"label":"o%d"}`, n))
	}
	long := strings.Repeat("é", formMaxText)
	form, toolUse = DecodeForm([]byte(`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"AskUserQuestion","tool_input":{"questions":[
		{"question":"` + long + `","options":[` + strings.Join(many, ",") + `]}]}}`))
	if form == nil || toolUse != nil || !form.Truncated || len(form.Questions[0].Options) != formMaxOptions ||
		len(form.Questions[0].Text) != formMaxText || !strings.HasSuffix(form.Questions[0].Text, "é") {
		t.Fatalf("bounded form = %+v, tool use %v", form, toolUse)
	}
	// More questions than are kept is a truncated form, not a refused one.
	five := strings.Repeat(`{"question":"q","options":[]},`, 5)
	if form, _ := DecodeForm([]byte(`{"hook_event_name":"PreToolUse","tool_name":"AskUserQuestion","tool_input":{"questions":[` +
		strings.TrimSuffix(five, ",") + `]}}`)); form == nil || len(form.Questions) != formMaxQuestions || !form.Truncated {
		t.Fatalf("five questions = %+v", form)
	}
}

// Native plan_and_permission_forms_and_what_is_not_a_form.
func TestDecodeFormPlanPermissionAndWhatIsNotAForm(t *testing.T) {
	plan, _ := DecodeForm([]byte(`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"ExitPlanMode","tool_input":{"plan":"1. do it"}}`))
	if plan == nil || plan.Kind != core.FormPlanApproval || plan.Plan == nil || *plan.Plan != "1. do it" {
		t.Fatalf("plan = %+v", plan)
	}
	for input, summary := range map[string]string{
		// As serde_json writes the value: compact, in the order given.
		`{"command":"ls"}`:                     `{"command":"ls"}`,
		`{ "b" : 1.50, "a" : [ true, null ] }`: `{"b":1.50,"a":[true,null]}`,
		`{"text":"<a> & é / \n"}`:              `{"text":"<a> & é / \n"}`,
		// A repeated member once: its first position, its last value.
		`{"a":1,"b":{"x":1,"y":2,"x":[3,{"k":1,"k":2}]},"a":"last"}`: `{"a":"last","b":{"x":[3,{"k":2}],"y":2}}`,
		`"plain text"`: "plain text",
		`null`:         "",
		`7`:            "7",
	} {
		permission, _ := DecodeForm([]byte(`{"hook_event_name":"PermissionRequest","session_id":"s","tool_name":"Bash","tool_input":` + input + `}`))
		if permission == nil || permission.Kind != core.FormPermission || permission.Tool == nil ||
			permission.Tool.Name != "Bash" || permission.Tool.Summary != summary {
			t.Errorf("permission for %s = %+v, want summary %q", input, permission, summary)
		}
	}
	if absent, _ := DecodeForm([]byte(`{"hook_event_name":"PermissionRequest","tool_name":"Bash"}`)); absent == nil || absent.Tool.Summary != "" {
		t.Errorf("permission without input = %+v", absent)
	}
	for _, other := range []string{
		`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"Bash","tool_input":{}}`,
		`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"AskUserQuestion","agent_id":"a","tool_input":{"questions":[{"question":"q","options":[]}]}}`,
		`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"AskUserQuestion","agent_type":null,"tool_input":{"questions":[{"question":"q","options":[]}]}}`,
		`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"AskUserQuestion","tool_input":{"questions":[]}}`,
		`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"q"}]}}`,
		`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"AskUserQuestion","tool_input":{"questions":[{"question":"q","options":[{"description":"no label"}]}]}}`,
		`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"ExitPlanMode","tool_input":{}}`,
		`{"hook_event_name":"PostToolUse","session_id":"s","tool_name":"AskUserQuestion","tool_input":{}}`,
		`{"hook_event_name":"PermissionRequest","session_id":"s","tool_name":"AskUserQuestion","tool_input":{"questions":[]}}`,
		`{"hook_event_name":"PermissionRequest","session_id":"s","tool_name":"ExitPlanMode","tool_input":{"plan":"p"}}`,
		`{"hook_event_name":"PermissionRequest","session_id":"s","tool_input":{}}`,
		`not json`,
	} {
		if form, _ := DecodeForm([]byte(other)); form != nil {
			t.Errorf("%s decoded as %+v", other, form)
		}
	}
}

// Native runtime/hook_protocol.rs decode_activity, the uncorrelated events
// that are neither a turn start nor a turn end (:152-175).
func TestDecodeActivityNamesApprovalPromptsAndFinishedTools(t *testing.T) {
	question := `"tool_name":"AskUserQuestion","tool_use_id":"toolu_q","tool_input":{"questions":[{"question":"q","options":[{"label":"a"}]}]}`
	for payload, want := range map[string]ports.ClaudeActivityKind{
		`{"hook_event_name":"Notification","session_id":"s","notification_type":"idle_prompt"}`:       ports.ClaudeIdlePrompt,
		`{"hook_event_name":"Notification","session_id":"s","notification_type":"permission_prompt"}`: ports.ClaudeApprovalPrompt,
		`{"hook_event_name":"PreToolUse","session_id":"s",` + question + `}`:                          ports.ClaudeApprovalPrompt,
		`{"hook_event_name":"PermissionRequest","session_id":"s","tool_name":"Bash","tool_input":{}}`: ports.ClaudeApprovalPrompt,
		`{"hook_event_name":"PostToolUse","session_id":"s","tool_name":"Bash","turn_id":null}`:        ports.ClaudeToolFinished,
		`{"hook_event_name":"PostToolUseFailure","session_id":"s","model":{"any":"value"}}`:           ports.ClaudeToolFinished,
	} {
		activity, ok := DecodeActivity([]byte(payload))
		if !ok || activity.Kind != want || activity.Session != "s" {
			t.Errorf("%s = %+v, %t, want %s", payload, activity, ok, want)
		}
		if form := strings.Contains(payload, `"tool_input"`) && want == ports.ClaudeApprovalPrompt; (activity.Form != nil) != form {
			t.Errorf("%s: form = %+v", payload, activity.Form)
		}
	}
	if activity, _ := DecodeActivity([]byte(`{"hook_event_name":"PreToolUse","session_id":"s",` + question + `}`)); activity.ToolUseID == nil || *activity.ToolUseID != "toolu_q" {
		t.Errorf("tool use = %v", activity.ToolUseID)
	}
	for _, refused := range []string{
		`{"hook_event_name":"Notification","session_id":"s","notification_type":"idle_prompt","agent_id":"other"}`,
		`{"hook_event_name":"Notification","session_id":"s"}`,
		`{"hook_event_name":"Notification","session_id":"s","notification_type":"permission_prompt","agent_id":"a"}`,
		`{"hook_event_name":"Notification","session_id":"s","notification_type":7}`,
		`{"hook_event_name":"PreToolUse","session_id":"s","tool_name":"Bash","tool_input":{}}`,
		`{"hook_event_name":"PreToolUse","session_id":"s","agent_type":"x",` + question + `}`,
		`{"hook_event_name":"PostToolUse","session_id":"s","agent_id":null}`,
		`{"hook_event_name":"PostToolUse","session_id":"s","turn_id":3}`,
		`{"hook_event_name":"PostToolUse","session_id":" "}`,
		`{"hook_event_name":"PostToolUse","session_id":7}`,
		`{"hook_event_name":"PostToolUse"}`,
		`{"hook_event_name":"PostToolUse","session_id":"s","session_id":"s"}`,
		`{"hook_event_name":"UserPromptSubmit","session_id":"s"}`,
		`{"hook_event_name":"Stop","session_id":"s"}`,
		`{"hook_event_name":"Interrupt","session_id":"s"}`,
		`{"session_id":"s"}`,
		`[]`,
	} {
		if activity, ok := DecodeActivity([]byte(refused)); ok {
			t.Errorf("%s decoded as %+v", refused, activity)
		}
	}
	// The form reader keeps the last of a repeated member, as serde's Value.
	if activity, ok := DecodeActivity([]byte(`{"hook_event_name":"PermissionRequest","session_id":"s","tool_name":"Read","tool_name":"Bash","tool_input":{}}`)); !ok || activity.Form.Tool.Name != "Bash" {
		t.Errorf("repeated tool_name = %+v, %t", activity, ok)
	}
	// The typed envelope refuses a repeat of a member it names and takes a
	// repeat of one it does not (serde: "duplicate field" for a struct
	// field, an unknown member ignored each time).
	if activity, ok := DecodeActivity([]byte(`{"hook_event_name":"PostToolUse","session_id":"s","cwd":"/first","cwd":"/second"}`)); !ok ||
		activity.Kind != ports.ClaudeToolFinished || activity.Session != "s" {
		t.Errorf("a repeated member the envelope does not name = %+v, %t; want the finished tool", activity, ok)
	}
	for _, named := range []string{"hook_event_name", "session_id", "turn_id", "notification_type", "agent_id", "agent_type", "model", "stop_hook_active"} {
		payload := `{"hook_event_name":"PostToolUse","session_id":"s","` + named + `":null,"` + named + `":null}`
		if named == "hook_event_name" || named == "session_id" {
			payload = `{"hook_event_name":"PostToolUse","session_id":"s","` + named + `":"` + map[string]string{"hook_event_name": "PostToolUse", "session_id": "s"}[named] + `"}`
		}
		if activity, ok := DecodeActivity([]byte(payload)); ok {
			t.Errorf("a repeated %s decoded as %+v", named, activity)
		}
	}
}

// Native drivers/claude/forms.rs version_from_path over channel.rs parse_build.
func TestFormVersionComesFromANativeInstallsPath(t *testing.T) {
	for path, want := range map[string]string{
		"/home/u/.local/share/claude/versions/2.1.325": "2.1.325",
		"/opt/claude/versions/0.9.10":                  "0.9.10",
		"/opt/claude/versions/2.1":                     "",
		"/opt/claude/versions/2.01.3":                  "",
		"/opt/claude/versions/2.1.3.4":                 "",
		"/opt/claude/versions/2.1.x":                   "",
		"/opt/claude/versions/2.1.99999999999":         "",
		"/opt/other/versions/2.1.325":                  "",
		"/opt/claude/2.1.325":                          "",
		"/usr/bin/node":                                "",
		"":                                             "",
	} {
		got := formVersionFromPath(path)
		if want == "" && got != nil || want != "" && (got == nil || *got != want) {
			t.Errorf("%q = %v, want %q", path, got, want)
		}
	}
}
