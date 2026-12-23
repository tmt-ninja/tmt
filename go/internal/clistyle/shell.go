package clistyle

import "strings"

// ShellWord quotes a word for a POSIX shell only when it needs it.
func ShellWord(word string) string {
	if word != "" && strings.IndexFunc(word, func(c rune) bool {
		return !(c < 0x80 && (c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || strings.ContainsRune("_@%+=:,./-", c)))
	}) < 0 {
		return word
	}
	return "'" + strings.ReplaceAll(word, "'", `'\''`) + "'"
}

// ShellLine joins words as one shell command line.
func ShellLine(words []string) string {
	quoted := make([]string, len(words))
	for i, word := range words {
		quoted[i] = ShellWord(word)
	}
	return strings.Join(quoted, " ")
}
