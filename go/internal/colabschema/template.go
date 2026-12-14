package colabschema

import (
	"strings"
	"unicode"
)

func validTemplateMetadata(kind string, value any) bool {
	switch kind {
	case "template":
		mark, ok := closedObject(value, []string{"name", "description"}, nil)
		if !ok || !validTemplateName(mark["name"]) {
			return false
		}
		for _, builtIn := range BuiltInTemplates() {
			if mark["name"] == builtIn.Name {
				return false
			}
		}
		description, ok := plainProjectionText(mark["description"], 200)
		return ok && strings.TrimFunc(description, func(point rune) bool {
			return point == 0xfeff || unicode.IsSpace(point)
		}) == description
	case "fromTemplate":
		mark, ok := closedObject(value, []string{"name"}, []string{"revision"})
		if !ok || !validTemplateName(mark["name"]) {
			return false
		}
		if value, present := mark["revision"]; present {
			revision, ok := value.(string)
			hex, prefixed := strings.CutPrefix(revision, "v1:")
			if !ok || !prefixed || len(hex) != 64 {
				return false
			}
			for i := range len(hex) {
				b := hex[i]
				if !(b >= '0' && b <= '9' || b >= 'a' && b <= 'f') {
					return false
				}
			}
		}
		return true
	default:
		return false
	}
}

func validTemplateName(value any) bool {
	name, ok := value.(string)
	if !ok || len(name) == 0 || len(name) > 40 {
		return false
	}
	for i := range len(name) {
		b := name[i]
		if !(b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || b == '-') {
			return false
		}
	}
	return true
}

// BuiltInTemplates is the ordered native catalog. Names are also reserved
// by template mark validation.
func BuiltInTemplates() []struct{ Name, Layout, Summary string } {
	return []struct{ Name, Layout, Summary string }{
		{"starter", "column", "Title, summary, sections and questions"},
		{"report", "column", "Summary, findings table and next steps"},
		{"review", "column", "Parts for the reader to confirm, and questions"},
		{"compare", "column", "Now and after, side by side"},
		{"board", "full", "A full-bleed status board"},
		{"gallery", "column", "The design-system components, to copy from"},
	}
}

// TemplateSelector admits a configured template name or page ID.
func TemplateSelector(text string) bool { return validTemplateName(text) }
