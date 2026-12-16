package colabcmd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagecheck"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// checkRefusal is a page check that found something: under --json the
// whole report is printed on stdout with the error, as Rust prints it.
type checkRefusal struct {
	code, message string
	report        object
}

func (r *checkRefusal) Error() string { return r.message }

// pageCheck is `page check FILE|- [--page ID]`: the offline markup check,
// and with --page the page's current document attachments resolve the
// colab-attachment: references.
func (c *command) pageCheck(ctx context.Context, args []string) error {
	file, id := args[0], ""
	switch {
	case len(args) == 3 && args[1] == "--page" && colabmodel.ValidGeneratedID(args[2]):
		id = args[2]
	case len(args) != 1:
		return errors.New("invalid Colab command")
	}
	source, err := readSource(c.stdin, file)
	if err != nil {
		return err
	}
	report, err := pagecheck.Check(source)
	if err != nil {
		return fmt.Errorf("%w: Page source is over the page size cap.", colabstore.ErrCapacity)
	}
	if id != "" && len(report.References) > 0 {
		err = serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
			v, err := o.Read(ctx, id)
			if err != nil {
				return err
			}
			report.ResolveReferences(documentMatches(v, report.References))
			return nil
		})
		if err != nil {
			return err
		}
	}
	name := file
	if file == "-" {
		name = "stdin"
	}
	out := reportJSON(report, len(source))
	if len(report.Findings) > 0 {
		return checkRefused(report, out, name)
	}
	if c.json {
		return c.print(out)
	}
	rows := fmt.Sprintf("file: %s\nquestions: %d shown, %d ignored\n", name, len(report.Questions), max(0, report.QuestionBlocks-len(report.Questions)))
	_, err = fmt.Fprint(c.out, rows)
	return err
}

// documentMatches counts, for each reference in first-use order, the page's
// current document attachments it names: a full ID, or its 8-digit prefix.
func documentMatches(v *page.View, refs []pagecheck.Reference) []int {
	candidates := v.AttachmentCandidates()
	matches := make([]int, len(refs))
	for i, ref := range refs {
		for _, c := range candidates {
			if c.Source == "document" && strings.HasPrefix(c.Selector.AttachmentID, ref.Token) {
				matches[i]++
			}
		}
	}
	return matches
}

func checkRefused(report pagecheck.Report, out object, what string) error {
	n := len(report.Findings)
	plural := "s"
	if n == 1 {
		plural = ""
	}
	code := "COLAB_PAGE_CHECK"
	for _, f := range report.Findings {
		if f.Fix != "" {
			code = f.Code
			break
		}
	}
	return &checkRefusal{code, fmt.Sprintf("%s has %d markup problem%s; the first is on line %d.", what, n, plural, report.Findings[0].Line), out}
}

func findingsJSON(findings []pagecheck.Finding) []object {
	out := make([]object, 0, len(findings))
	for _, f := range findings {
		message, ok := checkMessages[f.Code]
		if !ok {
			message = "See the reason code in the colab-v1 page markup check."
		}
		v := object{"code": f.Code, "severity": f.Severity, "element": f.Element, "ordinal": f.Ordinal, "id": f.ID, "line": f.Line, "message": message}
		if f.QuestionsSkipped != nil {
			v["questionsSkipped"] = *f.QuestionsSkipped
		}
		if f.Fix != "" {
			v["fix"] = f.Fix
		}
		out = append(out, v)
	}
	return out
}

func reportJSON(r pagecheck.Report, bytes int) object {
	hints := make([]object, 0, len(r.Hints))
	for _, code := range r.Hints {
		message, ok := hintMessages[code]
		if !ok {
			message = "See the hint code in the colab-v1 page markup check."
		}
		hints = append(hints, object{"code": code, "message": message})
	}
	count := func(admitted, blocks int) object {
		return object{"admitted": admitted, "ignored": max(0, blocks-admitted)}
	}
	return object{
		"format": "tmt-colab-page-check", "version": 1, "ok": len(r.Findings) == 0, "bytes": bytes,
		"questions": count(len(r.Questions), r.QuestionBlocks),
		"readings":  count(len(r.Readings), r.ReadingBlocks),
		"reviews":   count(len(r.Reviews), r.ReviewBlocks),
		"findings":  findingsJSON(r.Findings),
		"hints":     hints,
	}
}

// largeRewrite reports whether a write removed more than half of the base,
// counting whole lines between the shared first and last lines, as Rust's
// is_large_rewrite does for a rewrite with no shared middle line.
func largeRewrite(base, next string) (removed int, large bool) {
	if base == next {
		return 0, false
	}
	a, b := strings.SplitAfter(base, "\n"), strings.SplitAfter(next, "\n")
	start := 0
	for start < min(len(a), len(b)) && a[start] == b[start] {
		start++
	}
	end := 0
	for end < min(len(a), len(b))-start && a[len(a)-1-end] == b[len(b)-1-end] {
		end++
	}
	for _, line := range a[start : len(a)-end] {
		removed += len(line)
	}
	return removed, removed > len(base)/2
}
