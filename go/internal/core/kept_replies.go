package core

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// HasKeepPromptPrefix matches the native terminal-question marker without
// changing the prompt delivered to the provider.
func HasKeepPromptPrefix(prompt string) bool {
	question, found := strings.CutPrefix(prompt, "⚑")
	if !found {
		question, found = strings.CutPrefix(prompt, "/keep")
	}
	first, _ := utf8.DecodeRuneInString(question)
	return found && unicode.IsSpace(first) && strings.TrimSpace(question) != ""
}
