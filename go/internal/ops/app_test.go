package ops

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// run calls Main with files standing in for the streams, so neither is a
// terminal, as in the native capture.
func run(t *testing.T, argv ...string) (int, string, string) {
	t.Helper()
	dir := t.TempDir()
	open := func(name string) *os.File {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	stdout, stderr := open("out"), open("err")
	stdin, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	status := Main(append([]string{"tmt-ops"}, argv...), Streams{Stdin: stdin, Stdout: stdout, Stderr: stderr}, nil, nil)
	stdout.Close()
	stderr.Close()
	out, _ := os.ReadFile(filepath.Join(dir, "out"))
	errText, _ := os.ReadFile(filepath.Join(dir, "err"))
	return status, string(out), string(errText)
}

// Every captured command line that native answers without Core: help
// routes, version, completion, --json refusals and usage documents.
func TestEntryMatchesNativeWithoutCore(t *testing.T) {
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
	t.Setenv("NO_COLOR", "1")
	Version = "0.1.0-alpha.382"
	compared := 0
	for key, want := range cases {
		var argv []string
		if err := json.Unmarshal([]byte(key), &argv); err != nil {
			t.Fatal(err)
		}
		// Past parsing native discovers Core; those rows belong to the commands.
		// Checklist input validation is the checklist command's (S2).
		if hasSubstring(want.Stderr, "Could not find the tmt executable") || hasSubstring(want.Stdout, "SQUAD_CORE_UNAVAILABLE") ||
			hasSubstring(want.Stderr, "hyphenated UUID") || hasSubstring(want.Stdout, "CHECKLIST_INPUT_INVALID") {
			continue
		}
		compared++
		want.Stdout = cronPriorityCapture(rankingsCapture(want.Stdout, "", ""), "", "")
		want.Stderr = cronPriorityCapture(rankingsCapture(want.Stderr, "", ""), "", "")
		status, stdout, stderr := run(t, argv...)
		if status != want.Exit || stdout != want.Stdout || stderr != want.Stderr {
			t.Errorf("%s:\n got %d %q %q\nwant %d %q %q", key, status, stdout, stderr, want.Exit, want.Stdout, want.Stderr)
		}
	}
	t.Logf("compared %d command lines", compared)
}
