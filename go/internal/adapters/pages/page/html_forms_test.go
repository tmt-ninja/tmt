package page

import (
	"strings"
	"testing"
)

// An HTML page's question form comes from the markup the page checker
// admits; rewording the question changes the form, so an answer bound to
// the earlier form no longer applies and the question reopens.
func TestHTMLFormsFollowTheQuestionMarkup(t *testing.T) {
	const qid = "10000000-0000-4000-8000-000000000090"
	source := `<h1>Project notes</h1><tmt-question data-id="` + qid + `" data-kind="single" data-agent="answer-agent"><p data-question>Which heading should we use?</p><span data-choice>Keep it</span><span data-choice>Change it</span></tmt-question>`
	before := HTMLForms(source)
	f, ok := before[qid]
	if !ok || f.Prompt != "Which heading should we use?" || f.Kind != "single" || f.Round != 1 || len(f.Choices) != 2 || *f.Choices[1][0] != "Change it" {
		t.Fatal(before)
	}
	after := HTMLForms(strings.Replace(source, "should we use?", "should we publish?", 1))
	encode := func(m map[string]Form) *string {
		raw, err := m[qid].Encode()
		check(t, err)
		s := string(raw)
		return &s
	}
	if !FormApplies(encode(before), encode(before)) || FormApplies(encode(before), encode(after)) {
		t.Fatal("a reworded question kept its answer")
	}
	if len(HTMLForms("<p>No questions here?</p>")) != 0 {
		t.Fatal("prose became a form")
	}
}
