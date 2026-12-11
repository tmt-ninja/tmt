package cli

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// retired-commands.e2e.test.ts 'omits retired names and flags from help and
// shell completion while retaining neighboring commands': like native's
// clap_complete part, the bash script's root case lists every public command
// and visible alias in opts="...", the zsh root describe list names each as
// 'name:summary', and neither offers a retired command or flag.
func TestCompletionScriptsCarryClapRootCommands(t *testing.T) {
	neighbors := []string{"help", "init", "ls", "add", "name", "rm", "mv", "talk", "check", "whoami", "unbind",
		"config", "preamble", "x", "identity", "role", "reply", "result", "install", "completion", "upgrade", "learn",
		"this", "send", "read", "update"}
	stem := strings.ReplaceAll(flavor.Binary, "-", "__")
	script := func(shell string) string {
		var out strings.Builder
		if err := writeCompletionScript(&out, shell); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	for _, shell := range []string{"bash", "zsh"} {
		text := script(shell)
		for _, flag := range []string{"--pane", "--remark", "--dry-run", "--cleanup"} {
			if strings.Contains(text, flag) {
				t.Errorf("%s script offers retired %s", shell, flag)
			}
		}
		var root []string
		if shell == "bash" {
			match := regexp.MustCompile(`(?m)^\s+` + regexp.QuoteMeta(stem) + `\)\n\s+opts="([^"\n]+)"`).FindStringSubmatch(text)
			if match == nil {
				t.Fatalf("bash script has no clap root case for %s", stem)
			}
			root = strings.Fields(match[1])
		} else {
			match := regexp.MustCompile(`(?ms)^_` + regexp.QuoteMeta(stem) + `_static_commands\(\) \{\n(.*?)^\}`).FindStringSubmatch(text)
			if match == nil {
				t.Fatal("zsh script has no clap root commands function")
			}
			for _, line := range regexp.MustCompile(`'([^':]+):`).FindAllStringSubmatch(match[1], -1) {
				root = append(root, line[1])
			}
		}
		for _, name := range neighbors {
			if !slices.Contains(root, name) {
				t.Errorf("%s root completion lacks %q: %q", shell, name, root)
			}
		}
		if slices.Contains(root, "migrate") {
			t.Errorf("%s root completion offers the retired migrate", shell)
		}
	}
}
