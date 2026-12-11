package api

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestAPITerminalRenameMatchesNativeBytes is native api/terminal.rs
// decode_rename and rename on a live member's extra terminal: a name is
// cleaned for display and shows on terminal.list; a blank name, a non-string
// name and a missing name refuse; null clears; an unknown terminal is not
// found. Only terminal ids, the state root, the member and times are
// normalized.
func TestAPITerminalRenameMatchesNativeBytes(t *testing.T) {
	clock := regexp.MustCompile(`("[a-zA-Z]*(Ms|At)"):\d+`)
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		t.Cleanup(w.closeAll)
		var terminals []string
		normalize := func(text string) string {
			for _, id := range liveTerminalID.FindAllString(text, -1) {
				if !slices.Contains(terminals, id) {
					terminals = append(terminals, id)
				}
			}
			for i, id := range terminals {
				text = strings.ReplaceAll(text, id, fmt.Sprintf("<terminal-%d>", i+1))
			}
			text = strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", w.memberID, "<member>").Replace(text)
			return clock.ReplaceAllString(text, `$1:0`)
		}
		member := `{"identityId":"` + w.memberID + `"}`
		var got []string
		call := func(operation, input string) string {
			status, answer := w.api(operation, input)
			got = append(got, fmt.Sprintf("%s %s -> %d %s", operation, normalize(input), status, normalize(answer)))
			return answer
		}
		opened := call("terminal.open", member)
		id := liveTerminalID.FindString(opened)
		if id == "" {
			t.Fatalf("%s terminal.open answered no terminal: %s", w.rt.name, opened)
		}
		rename := func(name string) { call("terminal.rename", `{"terminalId":"`+id+`","name":`+name+`}`) }
		rename(`"  Build\u001b shell  "`)
		call("terminal.list", member)
		rename(`"   "`)
		rename(`42`)
		call("terminal.rename", `{"terminalId":"`+id+`"}`)
		rename(`null`)
		call("terminal.list", member)
		call("terminal.rename", `{"terminalId":"term_`+strings.Repeat("0", 32)+`","name":"x"}`)
		call("terminal.rename", `{"terminalId":"pty_`+strings.Repeat("0", 32)+`","name":"x"}`)
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	if !strings.Contains(strings.Join(answers["go"], "\n"), `"name":"Build shell"`) {
		t.Errorf("Go terminal.rename never showed the cleaned name: %q", answers["go"])
	}
	if native, ok := answers["native"]; ok {
		if len(native) != len(answers["go"]) {
			t.Fatalf("row counts differ: go %d, native %d\nnative: %q", len(answers["go"]), len(native), native)
		}
		for i, line := range answers["go"] {
			if line != native[i] {
				t.Errorf("terminal.rename differs\n    go: %s\nnative: %s", line, native[i])
			}
		}
	}
}
