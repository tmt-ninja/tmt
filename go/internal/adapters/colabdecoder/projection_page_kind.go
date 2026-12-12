package colabdecoder

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode"
)

// validateContentPageKind checks the page type, layout, and their dependent
// fields. Value-specific grammar for structured metadata is checked separately.
func validateContentPageKind(html string, meta map[string]any) error {
	pageType, _ := meta["pageType"].(string)
	_, typed := meta["pageType"]
	if typed && pageType != "shell" && pageType != "blocks" {
		return ErrRejected
	}
	if icon, present := meta["icon"]; present && !validPageIcon(icon) {
		return ErrRejected
	}
	if !validLayoutFields(meta) {
		return ErrRejected
	}
	if shell, present := meta["shell"]; present != (pageType == "shell") || present && !validShellMetadata(shell) {
		return ErrRejected
	}

	if work, present := meta["work"]; present && !validWorkMetadata(work) {
		return ErrRejected
	}
	for _, key := range []string{"template", "fromTemplate"} {
		if value, present := meta[key]; present && !validTemplateMetadata(key, value) {
			return ErrRejected
		}
	}
	for _, key := range []string{"owner", "priority", "next", "blocked", "team"} {
		if value, present := meta[key]; present && !validPageWorkField(key, value) {
			return ErrRejected
		}
	}
	if value, present := meta["pageState"]; present {
		state, _ := value.(string)
		if state != "todo" && state != "in-progress" && state != "done" {
			return ErrRejected
		}
	}
	for _, key := range []string{"publisherAgent", "originalAuthor"} {
		if value, present := meta[key]; present && !validPublisherLabel(value) {
			return ErrRejected
		}
	}
	if value, present := meta["title"]; present {
		if _, ok := value.(string); !ok {
			return ErrRejected
		}
	}
	switch pageType {
	case "shell":
		if html != "" || anyPageField(meta, "layout", "attachments", "work", "creator",
			"questions", "template", "fromTemplate", "pageState", "resources", "owner",
			"priority", "next", "blocked", "team") {
			return ErrRejected
		}
	case "blocks":
		if anyPageField(meta, "template", "layout", "layoutReason") {
			return ErrRejected
		}
	}
	conversion, hasConversion := meta["convertedAt"]
	if hasConversion && (pageType != "blocks" || !validProjectionMillis(conversion)) {
		return ErrRejected
	}
	if legacy, present := meta["legacyLayout"]; present {
		layout, ok := legacy.(map[string]any)
		if pageType != "blocks" || !hasConversion || !ok || !validLegacyLayout(layout) {
			return ErrRejected
		}
	}
	return nil
}

func anyPageField(meta map[string]any, keys ...string) bool {
	for _, key := range keys {
		if _, found := meta[key]; found {
			return true
		}
	}
	return false
}

func validLegacyLayout(layout map[string]any) bool {
	if !anyPageField(layout, "layout") || !validLayoutFields(layout) {
		return false
	}
	if anyPageField(layout, "layoutReason") {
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
	text, ok := reason.(string)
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
