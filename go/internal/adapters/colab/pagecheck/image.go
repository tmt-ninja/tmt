package pagecheck

import (
	"slices"
	"strings"
)

func (r *Report) images(nodes []*element) {
	seen := map[string]bool{}
	total := 0
	for _, n := range nodes {
		if n.name != "img" {
			continue
		}
		src := n.attr("src")
		if len(src) >= 11 && strings.EqualFold(src[:11], "data:image/") {
			if len(src) > maxImage {
				r.add(n, "warning", "image-data-oversized")
			}
			if total <= maxImages && total+len(src) > maxImages {
				r.add(n, "warning", "image-data-total")
			}
			total += len(src)
			continue
		}
		token, ok := strings.CutPrefix(src, "colab-attachment:")
		if !ok || seen[token] {
			continue
		}
		if !ValidQuestionID(token) && (len(token) != 8 || strings.Trim(token, "0123456789abcdef") != "") {
			r.add(n, "warning", "attachment-ref-invalid")
			continue
		}
		seen[token] = true
		r.References = append(r.References, Reference{token, n.ordinal, n.line})
		if len(seen) == maxReferences+1 {
			r.add(n, "warning", "attachment-ref-too-many")
		}
	}
}

// ResolveReferences adds page-backed findings in the first-use order of References.
func (r *Report) ResolveReferences(matches []int) {
	for i, ref := range r.References {
		if i >= len(matches) {
			break
		}
		if matches[i] == 1 {
			continue
		}
		code := "attachment-ref-unresolved"
		if matches[i] > 1 {
			code = "attachment-ref-ambiguous"
		}
		r.Findings = append(r.Findings, Finding{Element: "img", Ordinal: ref.ordinal, Line: ref.line, Severity: "warning", Code: code})
	}
	slices.SortStableFunc(r.Findings, compareFinding)
}
