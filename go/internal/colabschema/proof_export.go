package colabschema

import (
	"slices"
	"unicode/utf8"
)

// Exports for the throwaway page-owner proof (#8101). Not for main.

const MaxBlocks, MaxBlockBytes = maxBlocks, 4 << 20

// ApplyBlockOp applies one block operation in place, by today's rules.
func ApplyBlockOp(blocks, op map[string]any, timeMs any) error {
	return applyBlockOp(blocks, op, fieldsMap{"timeMs": timeMs}, nil)
}

// ValidBlock is today's rule for one block among the others.
func ValidBlock(id string, block, blocks map[string]any) bool { return validBlock(id, block, blocks) }

// FormatText sets or clears a mark on a range, by today's rules.
func FormatText(value, format map[string]any) (map[string]any, error) {
	next, _, err := editText(value, fieldsMap{"format": format}, "", nil)
	return next, err
}

// SpliceText replaces ranges of a text and keeps the marks around them.
func SpliceText(value map[string]any, hunks []Hunk) map[string]any {
	current := stringOf(value["s"])
	text := []rune(current)
	attrs := make([][]string, len(marks))
	list, _ := value["marks"].([]any)
	for _, raw := range list {
		m := obj(raw)
		i := slices.Index(marks, stringOf(m["mark"]))
		from, _ := jsonUint(m["from"])
		to, _ := jsonUint(m["to"])
		if attrs[i] == nil {
			attrs[i] = make([]string, len(text))
		}
		for j := from; j < to; j++ {
			attrs[i][j] = "true"
			if v := stringOf(m["value"]); v != "" {
				attrs[i][j] = v
			}
		}
	}
	for _, h := range slices.Backward(hunks) {
		text = slices.Replace(text, h.From, h.To, []rune(h.Text)...)
		for i, r := range attrs {
			if r != nil {
				attrs[i] = slices.Replace(r, h.From, h.To, make([]string, utf8.RuneCountInString(h.Text))...)
			}
		}
	}
	return markedText(string(text), attrs)
}
