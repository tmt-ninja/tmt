package drivers_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/claude"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/codex"
	"github.com/tmt-ninja/tmt/go/internal/adapters/drivers/gemini"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestProviderScreenFixtures(t *testing.T) {
	for _, d := range []ports.Driver{claude.Driver{}, codex.Driver{}, gemini.Driver{}} {
		for _, tc := range []struct {
			name string
			want ports.DriverState
		}{
			{"idle", ports.DriverIdle}, {"busy", ports.DriverBusy},
		} {
			name := d.Name() + "-" + tc.name
			t.Run(name, func(t *testing.T) {
				contents, err := os.ReadFile(filepath.Join("testdata", name+".txt"))
				if err != nil {
					t.Fatal(err)
				}
				if got := d.Classify(ports.Screen{Text: string(contents)}); got != tc.want {
					t.Fatalf("Classify = %v, want %v", got, tc.want)
				}
			})
		}
	}
}

// The frame of a resumed Codex 0.180.0 with warnings, before its first turn.
func TestResumedCodexScreenShowsAnEmptyInputLine(t *testing.T) {
	contents, err := os.ReadFile(filepath.Join("testdata", "codex-resumed.txt"))
	if err != nil {
		t.Fatal(err)
	}
	frame := string(contents)
	const empty = "› Ask Codex to do anything"
	for name, tc := range map[string]struct {
		screen string
		want   ports.DriverState
	}{
		"empty input line":   {frame, ports.DriverIdle},
		"draft":              {strings.Replace(frame, empty, "› half a thought", 1), ports.DriverUnknown},
		"draft of two lines": {strings.Replace(frame, empty, empty+"\n  and more", 1), ports.DriverUnknown},
		"trust question":     {strings.Replace(frame, empty, "Do you trust the contents of this directory?\n› 1. Yes, continue", 1), ports.DriverPrompt},
		"other dialog":       {strings.Replace(frame, empty, "Resume in which folder?\n› 1. This one", 1), ports.DriverUnknown},
		"running turn":       {strings.Replace(frame, "  Local", "• Working (2s • esc to interrupt)\n  Local", 1), ports.DriverBusy},
		"a shell after it":   {frame + "$ ", ports.DriverUnknown},
	} {
		if got := (codex.Driver{}).Classify(ports.Screen{Text: tc.screen}); got != tc.want {
			t.Errorf("%s: Classify = %v, want %v", name, got, tc.want)
		}
	}
}

func TestCodexComposerMustStillBeVisibleAtBottom(t *testing.T) {
	const prompt = "› Ask Codex to do anything"
	for _, tc := range []struct {
		screen string
		want   ports.DriverState
	}{
		{"\x1b[2m" + prompt + "\x1b[0m\n← for agents · ? for shortcuts\n", ports.DriverIdle},
		{prompt + "\nThe next response starts here.\n", ports.DriverUnknown},
		{"Would you like to run the following command?\n" + prompt, ports.DriverPrompt},
		{"• Working (2m 18s • esc to interrupt)\n" + strings.Repeat("\n", 12) + prompt, ports.DriverIdle},
	} {
		if got := (codex.Driver{}).Classify(ports.Screen{Text: tc.screen}); got != tc.want {
			t.Errorf("Classify(%q) = %v, want %v", tc.screen, got, tc.want)
		}
	}
}

// Real frames of Codex 0.180.0 at 80 and at 60 columns, where its status row
// takes two lines. Only the empty input line may read as idle.
func TestNarrowCodexScreenIsReadAsStrictlyAsAWideOne(t *testing.T) {
	contents, err := os.ReadFile(filepath.Join("testdata", "codex-narrow.txt"))
	if err != nil {
		t.Fatal(err)
	}
	const empty = "› Ask Codex to do anything"
	check := func(name, screen string, want ports.DriverState) {
		t.Helper()
		if got := (codex.Driver{}).Classify(ports.Screen{Text: screen}); got != want {
			t.Errorf("%s: Classify = %v, want %v\n%s", name, got, want, screen)
		}
	}
	// The same frame of a Codex that has no warnings.
	quiet := func(frame string) string {
		lines := strings.Split(strings.TrimRight(frame, "\n"), "\n")
		last, _, _ := strings.Cut(lines[len(lines)-1], "⚠")
		lines[len(lines)-1] = strings.TrimRight(last, " ")
		return strings.Join(lines, "\n")
	}
	frames := strings.Split(string(contents), "==== ")[1:]
	if len(frames) != 12 {
		t.Fatalf("%d frames", len(frames))
	}
	for _, section := range frames {
		name, frame, _ := strings.Cut(section, "\n")
		want := ports.DriverUnknown
		switch {
		case strings.HasPrefix(name, "empty"):
			want = ports.DriverIdle
		case strings.HasPrefix(name, "running turn"):
			want = ports.DriverBusy
		}
		check(name, frame, want)
		check(name+" without warnings", quiet(frame), want)
		if want != ports.DriverIdle {
			continue
		}
		for _, frame := range []string{frame, quiet(frame)} {
			change := func(from, to string) string {
				t.Helper()
				if strings.Count(frame, from) != 1 {
					t.Fatalf("%s has no single %q", name, from)
				}
				return strings.Replace(frame, from, to, 1)
			}
			check(name+", trust question", change(empty, "Do you trust the contents of this directory?\n› 1. Yes, continue"), ports.DriverPrompt)
			check(name+", dialog", change(empty, "Choose a model\n› 1. The first one"), ports.DriverUnknown)
			check(name+", draft that keeps the row", change(empty, "› half a thought"), ports.DriverUnknown)
			check(name+", two-line draft that keeps the row", change(empty, empty+"\n  second line"), ports.DriverUnknown)
			check(name+", turn that starts", change("  Local", "• Working (3s • esc to interrupt) · Running hook\n  Local"), ports.DriverBusy)
			check(name+", text above the status", change("  GPT-6.3", "  Choose a model\n  GPT-6.3"), ports.DriverUnknown)
			check(name+", text below the status", change("weekly 95% left", "weekly 95% left\n  Press a key"), ports.DriverUnknown)
			check(name+", no context", change("Context 0% used", "Something else"), ports.DriverUnknown)
		}
	}
}

func TestClaudeMemberQuestion(t *testing.T) {
	const question = "Trust this folder?"
	const choices = "❯ Yes, I trust this folder\n  No, exit"
	const idle = "\n─────\n❯\n─────\n  ? for shortcuts"
	for _, tc := range []struct {
		text string
		want ports.DriverState
	}{
		{"\x1b[1m" + question + "\x1b[0m\n\n  /example\n\n" + choices, ports.DriverPrompt},
		{question + "\nYes, I trust this folder\n❯ No, exit\n\nEnter to confirm · Esc to cancel", ports.DriverPrompt},
		{question + strings.Repeat("\n/example", 12) + "\n" + choices, ports.DriverPrompt},
		{"Yes, I trust this folder\n❯ No, exit", ports.DriverPrompt},
		{choices + idle, ports.DriverIdle},
		{"Yes, I trust this folder\nNo, exit", ports.DriverUnknown},
		{question + "\nYes, I trust this folder\nNo, exit", ports.DriverPrompt},
		{question + idle, ports.DriverIdle},
		{question + "\n❯ draft", ports.DriverUnknown},
		{question + "\n" + choices + "\n❯ [Pasted text #1 +2 lines]", ports.DriverUnknown},
		{question + "\nWorking (esc to interrupt)", ports.DriverBusy},
		{question + "\n" + choices + idle, ports.DriverIdle},
		{question + strings.Repeat("\noutput", 12), ports.DriverUnknown},
	} {
		if got := (claude.Driver{}).Classify(ports.Screen{Text: tc.text}); got != tc.want {
			t.Errorf("%q: got %v, want %v", tc.text, got, tc.want)
		}
	}
}
