package clistyle

import "testing"

// A command that TMT prints keeps its words when someone pastes it.
func TestShellLineQuotesWhatAShellWouldRead(t *testing.T) {
	for word, want := range map[string]string{
		"plain": "plain", "@x": "@x", "a=b": "a=b", "": "''", "two words": "'two words'", "it's": `'it'\''s'`,
		"a;b": "'a;b'", "$(id)": "'$(id)'", "`id`": "'`id`'", "*": "'*'", "~": "'~'", "#x": "'#x'", "é": "'é'",
	} {
		if got := ShellLine([]string{"tmt", word}); got != "tmt "+want {
			t.Errorf("%q: %s", word, got)
		}
	}
}
