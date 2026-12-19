// Package pagecheck checks Colab HTML fragments offline. No page, registry,
// attachment or clock access is needed to reproduce the markup verdict.
package pagecheck

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

const (
	maxSource            = 2 << 20
	maxDepth             = 512
	maxQuestions         = 50
	maxReviews           = 50
	maxReadings          = 50
	maxTitle             = 200
	maxChoices           = 20
	maxChoice            = 200
	maxChoiceDescription = 200
	maxDescription       = 2000
	maxAgent             = 64
	maxGroup             = 12
	maxLabel             = 24
	maxImage             = 32768
	maxImages            = 262144
	maxReferences        = 128
)

var ErrSourceTooLarge = errors.New("Colab page source exceeds 2 MiB")

type Finding struct {
	Element          string  `json:"element"`
	Ordinal          int     `json:"ordinal"`
	ID               *string `json:"id"`
	Line             int     `json:"line"`
	Severity         string  `json:"severity"`
	Code             string  `json:"code"`
	QuestionsSkipped *int    `json:"questionsSkipped,omitempty"`
	Fix              string  `json:"fix,omitempty"`
}

type QuestionBlock struct {
	ID, Agent     string
	Line, Ordinal int
}

type Choice struct {
	Label       string  `json:"label"`
	Description *string `json:"description,omitempty"`
}

type Question struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"`
	Title       string   `json:"title"`
	Description *string  `json:"description,omitempty"`
	Choices     []Choice `json:"choices"`
	Other       bool     `json:"other"`
	Agent       string   `json:"agent"`
	Group       *string  `json:"group"`
	Label       *string  `json:"label"`
}

type Group struct {
	ID        string   `json:"id"`
	Title     *string  `json:"title"`
	Questions []string `json:"questions"`
	Form      string   `json:"form,omitempty"`
	Split     bool     `json:"split,omitempty"`
}

type Review struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Agent     string   `json:"agent"`
	Questions []string `json:"questions"`
}

type Reading struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Agent string `json:"agent"`
	Why   string `json:"why"`
}

type Reference struct {
	Token         string
	ordinal, line int
}

type Report struct {
	QuestionSources                             []QuestionBlock
	Questions                                   []Question
	Groups                                      []Group
	Reviews                                     []Review
	Readings                                    []Reading
	QuestionBlocks, ReviewBlocks, ReadingBlocks int
	Findings                                    []Finding
	Hints                                       []string
	References                                  []Reference
}

func compareFinding(a, b Finding) int {
	return cmp.Or(cmp.Compare(a.Line, b.Line), cmp.Compare(a.Element, b.Element), cmp.Compare(a.Ordinal, b.Ordinal), cmp.Compare(a.Code, b.Code))
}

func (r *Report) add(n *element, severity, code string) *Finding {
	r.Findings = append(r.Findings, Finding{Element: n.name, Ordinal: n.ordinal, ID: n.optional("data-id"), Line: n.line, Severity: severity, Code: code})
	return &r.Findings[len(r.Findings)-1]
}

func Check(source string) (Report, error) {
	if len(source) > maxSource {
		return Report{}, ErrSourceTooLarge
	}
	nodes, deep, err := parse(source)
	if err != nil {
		return Report{}, err
	}
	r := Report{Questions: []Question{}, Groups: []Group{}, Reviews: []Review{}, Readings: []Reading{}, Findings: []Finding{}}
	if deep != nil {
		r.add(deep, "warning", "page-too-deep")
		return r, nil
	}
	r.hints(source, nodes)
	r.questions(nodes)
	r.images(nodes)
	r.ui(nodes)
	for _, n := range nodes {
		switch n.name {
		case "code":
			if n.class("language-mermaid") && n.parent.is("pre") && n.parent.parent.is("figure") && n.parent.parent.has("data-diagram") {
				if code, _, _ := diagram(n.text("")); code != "" {
					r.add(n, "warning", code).ID = nil
				}
			}
		case "tmt-thread-ref":
			if !colabmodel.ValidGeneratedID(n.attr("data-writer")) || !colabmodel.ValidGeneratedID(n.attr("data-thread")) || n.attrCount() != 2 {
				r.add(n, "warning", "thread-ref-invalid").ID = nil
			}
		}
	}
	slices.SortStableFunc(r.Findings, compareFinding)
	return r, nil
}

func jsSpace(c rune) bool { return c == '\ufeff' || c != '\u0085' && unicode.IsSpace(c) }

func collapse(s string) string { return strings.Join(strings.FieldsFunc(s, jsSpace), " ") }

func control(s string) bool {
	return strings.IndexFunc(s, func(c rune) bool { return c < 32 || c == 127 }) >= 0
}

func over(s string, limit int) bool { return utf8.RuneCountInString(s) > limit }

// Markup accepts lowercase UUID syntax, including the nil UUID.
func ValidQuestionID(s string) bool {
	return s == "00000000-0000-0000-0000-000000000000" || colabmodel.ValidCoreID(s)
}
