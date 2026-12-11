package core

import "testing"

// Native storage/requests/kept.rs::has_keep_prefix only admits a leading
// marker with whitespace and a question.
func TestHasKeepPromptPrefix(t *testing.T) {
	for _, example := range []struct {
		prompt string
		want   bool
	}{
		{"/keep what changed?", true},
		{"⚑\u2003question", true},
		{"/keep\t\n", false},
		{"/keepquestion", false},
		{" /keep question", false},
		{"⚑question", false},
		{"question", false},
	} {
		if got := HasKeepPromptPrefix(example.prompt); got != example.want {
			t.Errorf("HasKeepPromptPrefix(%q) = %t, want %t", example.prompt, got, example.want)
		}
	}
}
