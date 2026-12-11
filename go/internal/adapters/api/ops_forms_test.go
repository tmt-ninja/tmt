package api

import (
	"encoding/json/jsontext"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestOpsFormAnswersMatchNativeCheckedShape(t *testing.T) {
	opts := []core.FormOption{{Label: "a"}, {Label: "b"}, {Label: "c"}}
	form := core.ProviderForm{Kind: core.FormQuestion, Questions: []core.FormQuestionRow{
		{Choice: core.FormSingle, Options: opts, FreeText: true},
		{Choice: core.FormMultiple, Options: opts, FreeText: true},
	}}
	decode := func(answer string) (opsFormAnswerInput, bool) {
		return decodeOpsFormAnswer(jsontext.Value(`{"formId":"11111111-1111-4111-8111-111111111111","answer":` + answer + `}`))
	}
	input, ok := decode(`{"choices":[[],[2,0]],"other":["abc","xyz"]}`)
	if !ok {
		t.Fatal("native valid answer refused")
	}
	checked, fault := validateOpsFormAnswer(form, *input.Answer)
	want := []core.FormQuestionAnswer{{Picks: []uint64{}, Other: new("abc")}, {Picks: []uint64{0, 2}, Other: new("xyz")}}
	if fault != nil || !reflect.DeepEqual(checked.Questions, want) {
		t.Fatalf("checked answer: %+v, %v", checked, fault)
	}
	for _, bad := range []string{
		`{"choices":[[0,1],[0]]}`, `{"choices":[[0],[0]],"other":["abc",null]}`,
		`{"choices":[[],[]]}`, `{"choices":[[3],[0]]}`, `{"choices":[[0],[1,1]]}`,
		`{"choices":[[0]]}`, `{"choices":[[0],[0]],"other":[null]}`,
		`{"choices":[[],[0]],"other":["a\nb",null]}`, `{"choices":[[],[0]],"other":["",null]}`,
		`{"decision":"allow"}`,
	} {
		input, ok := decode(bad)
		if !ok {
			t.Fatalf("well-shaped mismatch rejected by envelope: %s", bad)
		}
		if _, fault := validateOpsFormAnswer(form, *input.Answer); fault == nil || fault.Code != "FORM_ANSWER_INVALID" {
			t.Fatalf("mismatch %s: %v", bad, fault)
		}
	}
	for _, bad := range []string{`null`, `{"decision":"other"}`, `{"choices":[null]}`, `{"choices":[[null]]}`,
		`{"choices":[[-1]]}`, `{"decision":"allow","extra":false}`} {
		if _, ok := decode(bad); ok {
			t.Fatalf("malformed answer accepted: %s", bad)
		}
	}
}
