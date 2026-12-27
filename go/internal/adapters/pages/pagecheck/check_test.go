package pagecheck

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBoundedSource(t *testing.T) {
	if _, err := Check(strings.Repeat("x", maxSource+1)); !errors.Is(err, ErrSourceTooLarge) {
		t.Fatal(err)
	}
	if _, err := Check(strings.Repeat("x", maxSource)); err != nil {
		t.Fatal(err)
	}
}

func TestReferenceResolution(t *testing.T) {
	report, err := Check(strings.Join([]string{`<img src="colab-attachment:0123abcd">`, `<img src="colab-attachment:0123abcd">`, `<img src="colab-attachment:89abcdef">`, `<img src="colab-attachment:11111111">`}, "\n"))
	if err != nil || len(report.Findings) != 0 || len(report.References) != 3 || report.References[1].Token != "89abcdef" {
		t.Fatalf("%+v %v", report, err)
	}
	report.ResolveReferences([]int{1, 0, 2})
	if len(report.Findings) != 2 {
		t.Fatal(report.Findings)
	}
	for i, c := range []string{"attachment-ref-unresolved", "attachment-ref-ambiguous"} {
		f := report.Findings[i]
		if f.Code != c || f.Ordinal != 3+i || f.Line != 3+i || f.Severity != "warning" || f.ID != nil {
			t.Errorf("%+v", f)
		}
	}
}

func TestImageBudgetsCountUTF8BytesAndReportFirstTotalOverflow(t *testing.T) {
	image := func(size int) string { return `<img src="DATA:image/` + strings.Repeat("a", size-13) + "é\">" }
	r, err := Check(strings.Repeat(image(maxImage), 8) + image(maxImage+1) + image(20))
	if err != nil || len(r.Findings) != 2 || r.Findings[0].Code != "image-data-oversized" || r.Findings[1].Code != "image-data-total" || r.Findings[0].Ordinal != 9 || r.Findings[1].Ordinal != 9 {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestDepthStopsBeforeJudgingAnyBlock(t *testing.T) {
	start := time.Now()
	report, err := Check("<tmt-question></tmt-question>" + strings.Repeat("<div>", 400000))
	if err != nil || len(report.Findings) != 1 || report.Findings[0].Code != "page-too-deep" || report.Findings[0].Ordinal != maxDepth+1 || report.QuestionBlocks != 0 {
		t.Fatalf("%+v %v", report, err)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("failed to stop at depth limit")
	}
}

func TestHintsAndIgnoredQuestionSources(t *testing.T) {
	const source = `<p hidden>Hidden?</p><p style="color:red">Question？</p>
<tmt-question data-id="bad" data-agent="editor"></tmt-question>
<tmt-question data-id="10000000-0000-4000-8000-000000000001" data-kind="short"><p data-question>Ready?</p></tmt-question>`
	r, err := Check(source)
	if err != nil || !slices.Equal(r.Hints, []string{"own-style-only", "prose-question", "question-description-missing"}) || len(r.QuestionSources) != 2 || r.QuestionSources[0] != (QuestionBlock{"bad", "editor", 2, 1}) || len(r.Questions) != 1 {
		t.Fatalf("%+v %v", r, err)
	}
	for _, src := range []string{"<p>OK? Fine.</p>", "<pre><p>OK?</p></pre>", "<blockquote><p>OK?</p></blockquote>", "<div hidden><p>OK?</p></div>", "<p>ok<span hidden>?</span></p>", "<style>:root{--ink:#000;--paper:#fff}</style>", "<!-- rule: hello -->"} {
		r, err := Check(src)
		if err != nil || len(r.Hints)+len(r.Findings) != 0 {
			t.Fatalf("%q: %+v %v", src, r, err)
		}
	}
}

func TestDesignMarkers(t *testing.T) {
	var v struct {
		Cases []struct {
			Name, Source string
			UsesDesign   bool
		}
	}
	readJSON(t, vectors+"design-marker-v1.json", &v)
	if len(v.Cases) < 20 {
		t.Fatal("empty markers")
	}
	for _, c := range v.Cases {
		if UsesDesign(c.Source) != c.UsesDesign {
			t.Error(c.Name)
		}
	}
}

func TestReportKeepsDocumentOrderAndSourceLinesSeparate(t *testing.T) {
	// The table tree builder moves the later image ahead of the one in the cell.
	report, err := Check("<table><tr><td><img data-id='cell' src='colab-attachment:invalid'></td></tr>\n<img data-id='before'\n src='colab-attachment:invalid'></table>")
	if err != nil || len(report.Findings) != 2 {
		t.Fatalf("%+v %v", report, err)
	}
	a, b := report.Findings[0], report.Findings[1]
	if a.Line != 1 || a.Ordinal != 2 || a.ID == nil || *a.ID != "cell" || b.Line != 3 || b.Ordinal != 1 || b.ID == nil || *b.ID != "before" {
		t.Fatalf("misattributed lines: %+v", report.Findings)
	}
}

func TestDesignFixesAndPinSelection(t *testing.T) {
	report, err := Check(`<meta name="tmt-ds" content="tmt-gui@unknown"><meta name="tmt-ds" content="tmt-gui"><tmt-ui-typo></tmt-ui-typo>`)
	if err != nil || len(report.Findings) != 2 || report.Findings[0].Code != "unknown-ds-release" || report.Findings[1].Code != "multiple-ds-pins" {
		t.Fatalf("%+v %v", report, err)
	}
	r, err := Check(`<meta name="tmt-ds" content="tmt-gui"><tmt-ui-buton></tmt-ui-buton>`)
	if err != nil || len(r.Findings) != 1 || r.Findings[0].Fix != "Did you mean <tmt-ui-button>?" {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestDepthBoundaryKeepsAdjacentSiblings(t *testing.T) {
	nested := strings.Repeat("<div>", maxDepth) + strings.Repeat("</div>", maxDepth)
	report, err := Check("<img src='colab-attachment:bad'>\n" + nested + "\n<img src='colab-attachment:bad'>")
	if err != nil || len(report.Findings) != 2 || report.Findings[0].Line != 1 || report.Findings[1].Line != 3 || report.Findings[1].Ordinal != 2 {
		t.Fatalf("%+v %v", report.Findings, err)
	}
}

func TestSavedCheckboxPreservesAuthoredBytes(t *testing.T) {
	prefix := "<input type=checkbox><h2>Prépare</h2>\r\n<!-- <input checked> --><label>"
	src := prefix + "<INPUT data-note='checked > café' type=CHECKBOX /></label>"
	next, ok := SetCheckbox(src, 1, true)
	if !ok || next != strings.Replace(src, "<INPUT ", "<INPUT checked ", 1) {
		t.Fatal(next)
	}
	if restored, ok := SetCheckbox(next, 1, false); !ok || restored != src {
		t.Fatal(restored)
	}
	if _, ok := SetCheckbox(src, 0, true); ok {
		t.Fatal("accepted before heading")
	}
	src = "<h2>Tasks</h2><template><input type=checkbox></template><fieldset><input type=checkbox></fieldset><p hidden><input type=checkbox></p><input type='checkbox' CHECKED = 'false' checked=1 aria-label='checked'>"
	for _, i := range []int{0, 1, 3} {
		if _, ok := SetCheckbox(src, i, true); ok {
			t.Fatal(i)
		}
	}
	if actual, ok := SetCheckbox(src, 2, false); !ok || actual != strings.Replace(src, " CHECKED = 'false' checked=1", "", 1) {
		t.Fatal(actual)
	}
}

func TestSummaryProjectionDeadlineAndOverlappingUnicode(t *testing.T) {
	const source = "<tmt-read data-id='r'><b data-title>界界界</b></tmt-read>"
	report := Report{Readings: []Reading{{ID: "r", Title: "界界界"}}}
	if got, err := summaryAnchorsUntil(source, report, nil, time.Now()); got != nil || !errors.Is(err, errSummaryBudget) {
		t.Fatalf("expired projection returned %v, %v", got, err)
	}
	got, err := SummaryAnchors(source, report, []ThreadQuote{{Key: "read", Exact: "界界界"}})
	if err != nil || !slices.Equal(got["r"], []string{"read"}) {
		t.Fatal(got, err)
	}
	// 66 identical runes contain 65 overlapping two-rune occurrences.
	for _, exact := range []string{"界界", ""} {
		if got, err := SummaryAnchors(strings.Repeat("界", 66), report, []ThreadQuote{{Exact: exact}}); got != nil || !errors.Is(err, errSummaryBudget) {
			t.Fatal(got, err)
		}
	}
}

func TestTemplateAgentSourceRanges(t *testing.T) {
	const literal = `<!-- <tmt-read data-agent=old> --><script>"<tmt-review>"</script>`
	const source = literal + `<tmt-read title="data-agent=old" DATA-Agent='old'></tmt-read><tmt-review data-agent hidden></tmt-review><tmt-question data-id="10000000-0000-4000-8000-000000000001"></tmt-question><tmt-read data-agent="unfinished"`
	const name = `a & "b"`
	const want = literal + `<tmt-read title="data-agent=old" DATA-Agent="a &amp; &quot;b&quot;"></tmt-read><tmt-review data-agent="a &amp; &quot;b&quot;" hidden></tmt-review><tmt-question data-agent="a &amp; &quot;b&quot;" data-id="10000000-0000-4000-8000-000000000001"></tmt-question><tmt-read data-agent="unfinished"`
	got, err := RewriteTemplateAgents(source, name)
	if err != nil || got != want {
		t.Fatal(got, err)
	}
	anon, err := RewriteTemplateAgents(got, "")
	if err != nil || anon != literal+`<tmt-read title="data-agent=old"></tmt-read><tmt-review hidden></tmt-review><tmt-question data-id="10000000-0000-4000-8000-000000000001"></tmt-question><tmt-read data-agent="unfinished"` {
		t.Fatal(anon, err)
	}
}
