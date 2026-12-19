package pagecheck

import (
	"encoding/json"
	"html"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const vectors = "../../../../../extensions/tmt-colab/contracts/vectors/"

func readJSON(t *testing.T, path string, dst any) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(raw, dst); err != nil {
		t.Fatal(err)
	}
}

// Same inputs and projections as tmt-colab/tests/page_markup_vectors.rs.
// The browser owns the expected verdicts, including duplicate counts and source positions.
func TestPageMarkupVectors(t *testing.T) {
	var corpus struct {
		Version int
		Limits  map[string]int
		Cases   []struct {
			Name     string
			Source   []string
			Admitted struct {
				Questions []Question
				Groups    []Group
				Reviews   []Review
				Readings  []Reading
			}
			Findings []Finding
		}
	}
	readJSON(t, vectors+"page-markup-v1.json", &corpus)
	if corpus.Version != 1 || len(corpus.Cases) < 164 {
		t.Fatalf("version %d, %d cases", corpus.Version, len(corpus.Cases))
	}
	want := map[string]int{"pageQuestions": maxQuestions, "pageReviews": maxReviews, "pageReadings": maxReadings, "titlePoints": maxTitle, "choices": maxChoices, "choicePoints": maxChoice, "choiceDescriptionPoints": maxChoiceDescription, "descriptionPoints": maxDescription, "agentPoints": maxAgent, "groupQuestions": maxGroup, "labelPoints": maxLabel, "dataImageBytes": maxImage, "dataImagesTotalBytes": maxImages, "attachmentRefs": maxReferences}
	if !reflect.DeepEqual(corpus.Limits, want) {
		t.Fatalf("limit drift %v", corpus.Limits)
	}
	used := map[string]bool{}
	for _, c := range corpus.Cases {
		for _, f := range c.Findings {
			used[f.Code] = true
		}
		t.Run(c.Name, func(t *testing.T) {
			got, err := Check(strings.Join(c.Source, "\n"))
			if err != nil {
				t.Fatal(err)
			}
			compare := func(name string, a, b any) {
				t.Helper()
				if !reflect.DeepEqual(a, b) {
					x, _ := json.Marshal(a)
					y, _ := json.Marshal(b)
					t.Errorf("%s: got %.560s want %.560s", name, x, y)
				}
			}
			compare("questions", got.Questions, c.Admitted.Questions)
			compare("groups", got.Groups, c.Admitted.Groups)
			compare("reviews", got.Reviews, append([]Review{}, c.Admitted.Reviews...))
			compare("readings", got.Readings, append([]Reading{}, c.Admitted.Readings...))
			slices.SortStableFunc(c.Findings, compareFinding)
			compare("findings", got.Findings, c.Findings)
		})
	}
	for _, code := range []string{"attachment-ref-unresolved", "attachment-ref-ambiguous", "image-data-total", "image-data-oversized"} {
		used[code] = true
	}
	var diagrams []struct{ Reason string }
	readJSON(t, vectors+"diagram-admission-v1.json", &diagrams)
	for _, d := range diagrams {
		if d.Reason != "" {
			used["diagram-"+d.Reason] = true
		}
	}
	for _, code := range codes() {
		if !used[code] {
			t.Errorf("uncovered or duplicate code %q", code)
		}
		delete(used, code)
	}
	if len(used) > 0 {
		t.Fatalf("missing codes %v", used)
	}
}

func TestDiagramVectors(t *testing.T) {
	var cases []struct {
		Source, Repeat, Suffix, Reason string
		Count, Line, Limit             int
	}
	readJSON(t, vectors+"diagram-admission-v1.json", &cases)
	if len(cases) < 11 {
		t.Fatal("missing diagram cases")
	}
	for i, c := range cases {
		src := c.Source + strings.Repeat(c.Repeat, c.Count) + c.Suffix
		var expected []string
		if c.Reason != "" {
			expected = []string{"diagram-" + c.Reason}
		}
		code, line, limit := diagram(src)
		if c.Reason == "" && code != "" || c.Reason != "" && (code != expected[0] || line != c.Line || limit != c.Limit) {
			t.Errorf("diagram %d got %s %d %d want %s %d %d", i, code, line, limit, c.Reason, c.Line, c.Limit)
		}
		report, err := Check(`<figure data-diagram><pre><code class="language-mermaid">` + html.EscapeString(src) + "</code></pre></figure>")
		var codes []string
		for _, f := range report.Findings {
			codes = append(codes, f.Code)
		}
		if err != nil || !slices.Equal(codes, expected) {
			t.Errorf("case %d got %v %v want %v", i, codes, err, expected)
		}
	}
}

// codes returns the stable offline markup vocabulary in native order.
func codes() []string {
	return []string{
		"page-too-deep",
		"thread-ref-invalid",
		"question-page-limit",
		"question-marker-misplaced",
		"question-choice-description-invalid",
		"question-description-invalid",
		"diagram-empty",
		"diagram-kind",
		"diagram-size",
		"diagram-directive",
		"diagram-lines",
		"question-id-invalid",
		"question-id-duplicate",
		"question-nested",
		"question-group-child-invalid",
		"question-group-id-invalid",
		"question-group-conflict",
		"question-group-limit",
		"question-heading-missing",
		"question-heading-multiple",
		"question-title-empty",
		"question-title-too-long",
		"question-title-control",
		"question-kind-invalid",
		"question-choices-too-many",
		"question-choice-empty",
		"question-choice-too-long",
		"question-choice-control",
		"question-choice-duplicate",
		"question-choices-missing",
		"question-choices-unexpected",
		"question-other-unexpected",
		"question-agent-invalid",
		"group-id-invalid",
		"group-id-duplicate",
		"group-nested",
		"group-title-missing",
		"group-title-multiple",
		"group-title-empty",
		"group-title-too-long",
		"group-title-control",
		"group-questions-too-many",
		"group-label-too-long",
		"group-label-control",
		"group-form-invalid",
		"question-form-invalid",
		"question-form-member",
		"reading-page-limit",
		"reading-id-invalid",
		"reading-id-duplicate",
		"reading-nested",
		"reading-heading-missing",
		"reading-heading-multiple",
		"reading-title-empty",
		"reading-title-too-long",
		"reading-title-control",
		"reading-agent-invalid",
		"reading-why-invalid",
		"review-page-limit",
		"review-id-invalid",
		"review-id-duplicate",
		"review-nested",
		"review-heading-missing",
		"review-heading-multiple",
		"review-title-empty",
		"review-title-too-long",
		"review-title-control",
		"review-agent-invalid",
		"group-empty",
		"image-data-oversized",
		"image-data-total",
		"attachment-ref-invalid",
		"attachment-ref-too-many",
		"attachment-ref-unresolved",
		"attachment-ref-ambiguous",
		"unknown-ui-class",
		"unknown-icon",
	}
}
