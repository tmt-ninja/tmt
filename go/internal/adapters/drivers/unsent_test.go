package drivers_test

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers"
)

// The frames are the last rows of real Claude and Codex windows, with colours.
func TestUnsentTextIsReadFromTheInputLine(t *testing.T) {
	contents, err := os.ReadFile(filepath.Join("testdata", "input-lines.ansi"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"cleared": "", "draft": "half a thought", "two": "first line second line",
		"long": strings.TrimSpace(strings.Repeat("word ", 60)), "menu": "/", "bang": "", "busy": "", "busydraft": "while busy"}
	frames := strings.Split(string(contents), "==== ")[1:]
	if len(frames) != 2*len(want) {
		t.Fatalf("%d frames", len(frames))
	}
	colour := regexp.MustCompile("\x1b\\[[0-9;]*m")
	for _, section := range frames {
		name, frame, _ := strings.Cut(section, "\n")
		_, tag, _ := strings.Cut(name, " ")
		for _, screen := range []string{frame, colour.ReplaceAllString(frame, "")} {
			if got := drivers.Unsent(screen); got != want[tag] {
				t.Errorf("%s: unsent = %q, want %q", name, got, want[tag])
			}
		}
	}
}

func TestUnsentTextOfOtherScreens(t *testing.T) {
	const rule = "────────────────────"
	for name, test := range map[string]struct{ screen, want string }{
		"a faint hint":             {rule + "\n❯ \x1b[2mtry to fix the tests\x1b[0m\n" + rule, ""},
		"a colour is not faint":    {rule + "\n❯ \x1b[38;2;2;2;2mhalf a thought\x1b[39m\n" + rule, "half a thought"},
		"faint in one sequence":    {rule + "\n❯ \x1b[0;2;38;5;244mtry it\x1b[22m\n" + rule, ""},
		"no rules":                 {"• Done.\n\n› half a thought\n\n  gpt · ~/dev · Context 3% used", "half a thought"},
		"no rules, two lines":      {"› half a\n  thought\n\n  ? for shortcuts", "half a thought"},
		"an old message":           {"› my old question\n" + strings.Repeat("an answer\n", 15), ""},
		"an old message and rules": {"❯ my old question\n\n● Done.\n" + rule + "\n❯ \n" + rule + "\n  status", ""},
		"a shell":                  {"$ ls\nfile\n$ ", ""},
		"nothing":                  {"", ""},
	} {
		if got := drivers.Unsent(test.screen); got != test.want {
			t.Errorf("%s: unsent = %q, want %q", name, got, test.want)
		}
	}
}
