package colabschema

import (
	"cmp"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// marks is the native mark order: the five flags, then the valued marks. It
// breaks a tie between two runs that start and end together.
var marks = []string{"bold", "italic", "code", "strike", "underline", "link", "agent", "block", "color", "highlight"}

const flagMarks = 5

var palette = []string{"grey", "brown", "orange", "yellow", "green", "blue", "purple", "pink", "red"}

// IsFlagMark reports a mark that carries no value.
func IsFlagMark(mark string) bool {
	index := slices.Index(marks, mark)
	return index >= 0 && index < flagMarks
}

// ValidMarkValue checks the value of a link, agent, block, color or highlight mark.
func ValidMarkValue(mark, value string) bool {
	switch mark {
	case "color", "highlight":
		return slices.Contains(palette, value)
	case "link":
		return safeURL(value, "https://", "http://", "mailto:")
	case "agent":
		return value != "" && len(value) <= 128 && strings.IndexFunc(value, breaksURL) == -1
	case "block":
		// A block on this page, or on another as `<pageId>/<blockId>` (#6208).
		page, block, nested := strings.Cut(value, "/")
		if !nested {
			return colabmodel.ValidGeneratedID(value)
		}
		return colabmodel.ValidGeneratedID(page) && colabmodel.ValidGeneratedID(block)
	}
	return false
}

func breaksURL(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) }

// linkBytes is the most that a link has.
const linkBytes = 2048

// safeURL is at most linkBytes, one of the schemes and something after it,
// and no control or white space character.
func safeURL(value string, schemes ...string) bool {
	if len(value) > linkBytes || strings.IndexFunc(value, breaksURL) != -1 {
		return false
	}
	for _, scheme := range schemes {
		if len(value) > len(scheme) && strings.HasPrefix(value, scheme) {
			return true
		}
	}
	return false
}

// attachmentToken is a `colab-attachment:` reference: 8 lowercase hex digits
// or a full attachment ID.
func attachmentToken(value string) bool {
	token, found := strings.CutPrefix(value, "colab-attachment:")
	if !found {
		return false
	}
	if len(token) == 8 && strings.IndexFunc(token, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f')
	}) == -1 {
		return true
	}
	return colabmodel.ValidGeneratedID(token)
}

func imageSource(value string) bool { return attachmentToken(value) || safeURL(value, "https://") }

func fileHref(value string) bool {
	return attachmentToken(value) || safeURL(value, "https://", "http://", "mailto:")
}

// validBlockText admits line feeds and tabs and no other control character.
func validBlockText(value string, maxBytes int) bool {
	return len(value) <= maxBytes && strings.IndexFunc(value, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\t'
	}) == -1
}

// mark is one run of a mark over Unicode scalar offsets [From, To).
type mark struct {
	From, To int
	Kind     int
	Value    string
}

// validTextValue checks `{"s","marks"}`: text within maxBytes, marks only
// when rich, every range inside the text with a valid value, at most one
// value per mark and character, and exactly the canonical runs.
func validTextValue(value any, rich bool, maxBytes int) bool {
	object, ok := closedObject(value, []string{"s", "marks"}, nil)
	if !ok {
		return false
	}
	text, ok := object["s"].(string)
	given, isList := object["marks"].([]any)
	if !ok || !isList || !validBlockText(text, maxBytes) || !rich && len(given) != 0 {
		return false
	}
	if len(given) == 0 {
		return true
	}
	length := len([]rune(text))
	// attrs[mark][character] is the run's value, interned from 1; 0 is unmarked.
	attrs := make([][]string, len(marks))
	parsed := make([]mark, 0, len(given))
	for _, value := range given {
		entry, ok := closedObject(value, []string{"from", "to", "mark"}, []string{"value"})
		if !ok {
			return false
		}
		name, _ := entry["mark"].(string)
		index := slices.Index(marks, name)
		from, fromOK := browserInteger(entry["from"])
		to, toOK := browserInteger(entry["to"])
		if index < 0 || !fromOK || !toOK || from >= to || to > uint64(length) {
			return false
		}
		var markValue string
		if index < flagMarks {
			if has(entry, "value") {
				return false
			}
			markValue = "true"
		} else {
			text, ok := entry["value"].(string)
			if !ok || !ValidMarkValue(name, text) {
				return false
			}
			markValue = text
		}
		if attrs[index] == nil {
			attrs[index] = make([]string, length)
		}
		for i := from; i < to; i++ {
			if attrs[index][i] != "" {
				return false
			}
			attrs[index][i] = markValue
		}
		// The canonical value spells numbers as integers.
		if !integerLiteral(entry["from"], from) || !integerLiteral(entry["to"], to) {
			return false
		}
		parsed = append(parsed, mark{int(from), int(to), index, markValue})
	}
	canonical := canonicalMarks(attrs)
	if len(canonical) != len(parsed) {
		return false
	}
	for i := range canonical {
		if canonical[i] != parsed[i] {
			return false
		}
	}
	return true
}

func integerLiteral(value any, n uint64) bool {
	number, ok := value.(interface{ String() string })
	return ok && number.String() == strconv.FormatUint(n, 10)
}

// canonicalMarks is the native projection: maximal runs of one mark and
// value, ordered by start, end and mark.
func canonicalMarks(attrs [][]string) []mark {
	var runs []mark
	for kind, values := range attrs {
		for start := 0; start < len(values); {
			end := start + 1
			for end < len(values) && values[end] == values[start] {
				end++
			}
			if values[start] != "" {
				runs = append(runs, mark{start, end, kind, values[start]})
			}
			start = end
		}
	}
	slices.SortFunc(runs, func(a, b mark) int {
		return cmp.Or(cmp.Compare(a.From, b.From), cmp.Compare(a.To, b.To), cmp.Compare(a.Kind, b.Kind))
	})
	return runs
}

// RichTextValue is the canonical `{"s","marks"}` projection of a Y.Text's
// runs, or false when a run's mark is unknown or its value invalid. A flag
// mark's value is nil.
func RichTextValue(runs []TextRun) (map[string]any, bool) {
	var text strings.Builder
	length := 0
	for _, run := range runs {
		text.WriteString(run.Text)
		length += len([]rune(run.Text))
	}
	attrs := make([][]string, len(marks))
	at := 0
	for _, run := range runs {
		count := len([]rune(run.Text))
		for name, value := range run.Marks {
			index := slices.Index(marks, name)
			if index < 0 || (index < flagMarks) != (value == nil) ||
				value != nil && !ValidMarkValue(name, *value) {
				return nil, false
			}
			stored := "true"
			if value != nil {
				stored = *value
			}
			if attrs[index] == nil {
				attrs[index] = make([]string, length)
			}
			for i := at; i < at+count; i++ {
				attrs[index][i] = stored
			}
		}
		at += count
	}
	return markedText(text.String(), attrs), true
}

func markedText(text string, attrs [][]string) map[string]any {
	projected := make([]any, 0)
	for _, run := range canonicalMarks(attrs) {
		entry := map[string]any{
			"from": json.Number(strconv.Itoa(run.From)),
			"to":   json.Number(strconv.Itoa(run.To)),
			"mark": marks[run.Kind],
		}
		if run.Kind >= flagMarks {
			entry["value"] = run.Value
		}
		projected = append(projected, entry)
	}
	return map[string]any{"s": text, "marks": projected}
}

// TextRun is one run of a Y.Text: its characters and the marks on them.
type TextRun struct {
	Text  string
	Marks map[string]*string
}

// ValidMark reports whether mark names an inline mark.
func ValidMark(mark string) bool { return slices.Contains(marks, mark) }
