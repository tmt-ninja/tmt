package claude

import (
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

// Mirrors keys_follow_the_captured_claude_forms_on_captured_versions_only.
func TestProviderFormsUseNativeClaudeKeyPlan(t *testing.T) {
	options := []core.FormOption{{Label: "a"}, {Label: "b"}, {Label: "c"}}
	single := core.FormQuestionRow{Choice: core.FormSingle, Options: options, FreeText: true}
	multiple := core.FormQuestionRow{Choice: core.FormMultiple, Options: options, FreeText: true}
	down, enter, escape := ports.KeyStep{Key: "Down"}, ports.KeyStep{Key: "Enter"}, ports.KeyStep{Key: "Escape"}
	text := ports.KeyStep{Literal: "abc"}
	pickSecond := core.FormQuestionAnswer{Picks: []uint64{1}}
	pickThird := core.FormQuestionAnswer{Picks: []uint64{2}}
	toggles := core.FormQuestionAnswer{Picks: []uint64{0, 2}}
	other := core.FormQuestionAnswer{Other: new("abc")}
	for _, test := range []struct {
		questions []core.FormQuestionRow
		answers   []core.FormQuestionAnswer
		want      []ports.KeyStep
	}{
		{[]core.FormQuestionRow{single, multiple, single}, []core.FormQuestionAnswer{pickSecond, toggles, other},
			[]ports.KeyStep{down, enter, enter, down, down, enter, down, down, enter, down, down, down, text, enter, enter}},
		{[]core.FormQuestionRow{single}, []core.FormQuestionAnswer{pickThird}, []ports.KeyStep{down, down, enter}},
		{[]core.FormQuestionRow{single}, []core.FormQuestionAnswer{other}, []ports.KeyStep{down, down, down, text, enter}},
		{[]core.FormQuestionRow{multiple}, []core.FormQuestionAnswer{{Picks: toggles.Picks, Other: other.Other}},
			[]ports.KeyStep{enter, down, down, enter, down, text, down, enter, enter}},
	} {
		form := core.ProviderForm{Kind: core.FormQuestion, Questions: test.questions}
		answer := core.FormAnswer{Questions: test.answers}
		if got := FormKeys(form, "2.1.325", answer); !reflect.DeepEqual(got, test.want) {
			t.Fatalf("question keys = %+v, want %+v", got, test.want)
		}
		form.Truncated = true
		if got := FormKeys(form, "2.1.325", answer); got != nil {
			t.Fatalf("truncated form offered keys: %+v", got)
		}
	}
	plan := core.ProviderForm{Kind: core.FormPlanApproval}
	allow := core.FormAnswer{Decision: new(true)}
	deny := core.FormAnswer{Decision: new(false)}
	if got := FormKeys(plan, "2.1.325", allow); !reflect.DeepEqual(got, []ports.KeyStep{down, enter}) {
		t.Fatalf("manual approval keys = %+v", got)
	}
	if got := FormKeys(plan, "2.1.325", deny); !reflect.DeepEqual(got, []ports.KeyStep{escape}) {
		t.Fatalf("plan denial keys = %+v", got)
	}
	if FormKeys(plan, "2.1.326", allow) != nil || FormKeys(core.ProviderForm{Kind: core.FormPermission}, "2.1.325", allow) != nil {
		t.Fatal("uncaptured version or permission form offered keys")
	}
}
