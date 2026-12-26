package cli

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

func TestARestoreWithNewConversationsNamesTheWayBack(t *testing.T) {
	file := "/state/earlier.json"
	commands := map[string]string{"alpha": "run alpha"}
	text := freshText([]string{"alpha", "bravo"}, commands, &file)
	for _, want := range []string{"2 members start in a new conversation. Members that run stay as they are.\n",
		"  alpha: run alpha\n", "No earlier conversation is known for: bravo\n"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q is missing in:\n%s", want, text)
		}
	}
	var many []string
	for i := range freshOnScreen + 1 {
		name := fmt.Sprint("m", i)
		many, commands[name] = append(many, name), "run "+name
	}
	if text := freshText(many, commands, &file); !strings.Contains(text, file) || strings.Contains(text, "run m0") {
		t.Errorf("a big team is not sent to the file:\n%s", text)
	}
	if text := freshText(many, commands, nil); !strings.Contains(text, "  m8: run m8\n") {
		t.Errorf("without a file the commands are lost:\n%s", text)
	}
	if text := freshText([]string{"alpha"}, nil, nil); strings.Contains(text, "not lost") || !strings.HasPrefix(text, "1 member starts in") {
		t.Errorf("nobody has an earlier conversation:\n%s", text)
	}
}

func TestTheWordsThatOpenAConversation(t *testing.T) {
	const session = "ed3e0815-19b0-468f-897d-c4217150d2df"
	for driver, want := range map[core.DriverName][]string{
		core.DriverClaude: {"--resume", session, "--model", "m", "--effort", "high"},
		core.DriverCodex:  {"resume", "-m", "m", "-c", `model_reasoning_effort="high"`, session},
		core.DriverAgy:    {"--conversation", session, "--model", "m"},
		"pi":              {"--session", session, "--model", "m", "--thinking", "high"},
	} {
		if got, err := conversationArguments(driver, session, "m", "high"); err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %q, %v", driver, got, err)
		}
	}
	if _, err := conversationArguments(core.DriverGemini, session, "", ""); err == nil {
		t.Error("a tool without such a command got one")
	}
}
