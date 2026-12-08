package claude

import (
	"os"
	"regexp"
	"testing"
)

// The sentence is native's bytes, read from native's source, and only the
// presence of CLAUDE_JOB_DIR selects it.
func TestMissingCallerPaneHintIsNativeSentenceSelectedByPresence(t *testing.T) {
	source, err := os.ReadFile("../../../../../rust/crates/tmt-adapters/src/drivers/claude.rs")
	if err != nil {
		t.Fatal(err)
	}
	native := regexp.MustCompile(`"(This command may run inside a Claude background session[^"]*)"`).FindSubmatch(source)
	if native == nil || string(native[1]) != missingCallerPaneHint {
		t.Fatalf("the hint is not native's sentence:\n Go: %s\nnative: %s", missingCallerPaneHint, native)
	}
	for name, tc := range map[string]struct {
		value   string
		present bool
		want    bool
	}{
		"unset":         {"", false, false},
		"set and empty": {"", true, true},
		"set":           {"/tmp/job", true, true},
	} {
		asked := ""
		hint, ok := MissingCallerPaneHint(func(key string) (string, bool) {
			asked = key
			return tc.value, tc.present
		})
		if ok != tc.want || asked != "CLAUDE_JOB_DIR" || ok && hint != missingCallerPaneHint || !ok && hint != "" {
			t.Errorf("%s: hint %q, %v after asking for %q", name, hint, ok, asked)
		}
	}
	if hint, ok := MissingCallerPaneHint(nil); ok || hint != "" {
		t.Errorf("no lookup: %q, %v", hint, ok)
	}
}
