package ops

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/tui"
)

func TestProviderFormsParseWholeOrNotAtAll(t *testing.T) {
	form := `{"formId":"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa","identityId":"bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb","openedMs":10,
		"kind":"question","truncated":true,"answerable":false,"answerIn":"terminal",
		"questions":[{"text":"Which?","choice":"single","options":[{"label":"One"}],"freeText":false}]}`
	parse := func(text string) ([]providerForm, bool) {
		value, err := Decode([]byte(text))
		if err != nil {
			t.Fatal(err)
		}
		return parseProviderForms(value)
	}
	if forms, ok := parse(`{"forms":[]}`); !ok || len(forms) != 0 {
		t.Fatal("an empty list is a read")
	}
	if _, ok := parse(`{}`); ok {
		t.Fatal("a missing list is no read")
	}
	if forms, ok := parse(`{"forms":[` + form + `]}`); !ok || !forms[0].truncated || forms[0].questions[0].options[0].label != "One" {
		t.Fatalf("parsed: %+v", forms)
	}
	if _, ok := parse(`{"forms":[` + form + `,` + form + `]}`); ok {
		t.Fatal("a repeated form id refuses the list")
	}
}

func TestASingleChoiceAnswerTakesOneOptionOrOtherText(t *testing.T) {
	draft := newFormDraft(providerForm{kind: "question", questions: []providerQuestion{{text: "Which?", choice: "single",
		options: []providerOption{{label: "One"}, {label: "Two"}}, freeText: true}}})
	if _, ok := draft.questionAnswer(); ok {
		t.Fatal("nothing chosen yet")
	}
	draft.edit(formField{question: 0, option: 1}, tui.KeyEvent{})
	draft.edit(formField{question: 0, option: 0}, tui.KeyEvent{})
	if answer, ok := draft.questionAnswer(); !ok || Encode(answer) != `{"choices":[[0]],"other":[null]}` {
		t.Fatalf("one option: %s", Encode(answer))
	}
	draft.edit(formField{other: true, question: 0}, plainKey(tui.CharKey('x')))
	if answer, ok := draft.questionAnswer(); !ok || Encode(answer) != `{"choices":[[]],"other":["x"]}` {
		t.Fatalf("other text replaces the option: %s", Encode(answer))
	}
}
