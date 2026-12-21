package ops

import (
	"encoding/json"
	"os"
	"testing"
)

// testdata/usage_native.json holds tmt-ops 0.1.0-alpha.382's answer to
// command lines that fail parsing or route to help, captured like the help
// pages; each with and without --json.
func TestParseErrorsMatchNative(t *testing.T) {
	raw, err := os.ReadFile("testdata/usage_native.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases map[string]struct {
		Exit   int    `json:"exit"`
		Stdout string `json:"stdout"`
		Stderr string `json:"stderr"`
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	root := Grammar("0.1.0-alpha.382")
	compared := 0
	defer func() { t.Logf("compared %d parse failures", compared) }()
	for key, want := range cases {
		var argv []string
		if err := json.Unmarshal([]byte(key), &argv); err != nil {
			t.Fatal(err)
		}
		if !hasSubstring(want.Stderr, "For more information, try '--help'.") {
			continue
		}
		if containsJSON(argv) || argv[0] == "help" || len(argv) > 1 && argv[1] == "help" {
			continue
		}
		compared++
		_, perr := root.Parse(argv)
		if perr == nil {
			t.Errorf("%s: parsed; want %q", key, want.Stderr)
			continue
		}
		want.Stderr = cronPriorityCapture(want.Stderr, "", "")
		if perr.Text != want.Stderr {
			t.Errorf("%s:\n--- got\n%s--- want\n%s", key, perr.Text, want.Stderr)
		}
	}
}

func containsJSON(argv []string) bool {
	for _, word := range argv {
		if word == "--json" {
			return true
		}
	}
	return false
}

func hasSubstring(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
