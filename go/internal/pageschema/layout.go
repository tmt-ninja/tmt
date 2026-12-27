package colabschema

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode"
)

func validLegacyLayout(layout map[string]any) bool {
	if !has(layout, "layout") || !validLayoutFields(layout) {
		return false
	}
	if has(layout, "layoutReason") {
		return len(layout) == 2
	}
	return len(layout) == 1
}

func validLayoutFields(meta map[string]any) bool {
	layout, _ := meta["layout"].(string)
	if _, found := meta["layout"]; found && layout != "column" && layout != "full" && layout != "canvas" {
		return false
	}
	reason, present := meta["layoutReason"]
	if (layout == "canvas") != present {
		return false
	}
	if !present {
		return true
	}
	return validLayoutReason(reason)
}

// validLayoutReason is one trimmed line, so `ls` and `show` print it as it is.
func validLayoutReason(value any) bool {
	text, ok := value.(string)
	return ok && len(text) > 0 && len(text) <= 1024 && strings.TrimSpace(text) == text &&
		strings.IndexFunc(text, unicode.IsControl) == -1
}

func validProjectionMillis(value any) bool {
	switch number := value.(type) {
	case json.Number:
		integer, err := strconv.ParseUint(string(number), 10, 64)
		return err == nil && integer <= 9_007_199_254_740_991
	case uint64:
		return number <= 9_007_199_254_740_991
	case int64:
		return number >= 0 && number <= 9_007_199_254_740_991
	default:
		return false
	}
}
