package api

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// TestBuiltInMemberPaneNameWhoamiUnbindMatchesNative pins native
// binding_command.rs run_with for a caller in a built-in member's own pane
// (CLI-29b2): name, whoami and unbind take the pty host (select_caller with
// TMT_PTY_PANE and no tmux locator), whose supervisor authenticates the
// caller. Worker starts with run --host pty; once run has confirmed the
// launch its shell runs whoami, unbind, whoami, name Helper and whoami.
// Each row is the command's status and normalized output, on both runtimes.
func TestBuiltInMemberPaneNameWhoamiUnbindMatchesNative(t *testing.T) {
	ids := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	commands := [][]string{{"whoami", "--json"}, {"unbind", "--json"}, {"whoami", "--json"}, {"name", "Helper", "--json"}, {"whoami", "--json"}}
	answers := map[string][]string{}
	forEachLiveAPIRuntime(t, func(t *testing.T, w *liveAPIWorld) {
		dir := filepath.Join(w.sandbox, "member-caller")
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		proceed, stop := filepath.Join(dir, "proceed"), filepath.Join(dir, "stop")
		script := fmt.Sprintf("while [ ! -e %q ]; do sleep 0.05; done", proceed)
		for i, command := range commands {
			out := filepath.Join(dir, fmt.Sprint(i))
			script += fmt.Sprintf("; %q %s > %q 2>&1; printf '%%s' \"$?\" > %q.status", w.rt.executable, strings.Join(command, " "), out, out)
		}
		script += fmt.Sprintf("; while [ ! -e %q ]; do sleep 0.1; done", stop)
		t.Cleanup(func() { _ = os.WriteFile(stop, nil, 0o600) })
		w.startBuiltInMember("Worker", "sh", "-c", script)
		if err := os.WriteFile(proceed, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		last := filepath.Join(dir, fmt.Sprint(len(commands)-1)+".status")
		for deadline := time.Now().Add(30 * time.Second); ; {
			if _, err := os.Stat(last); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: the member pane's commands never finished", w.rt.name)
			}
			time.Sleep(50 * time.Millisecond)
		}
		var got []string
		for i, command := range commands {
			out := filepath.Join(dir, fmt.Sprint(i))
			status, _ := os.ReadFile(out + ".status")
			text, _ := os.ReadFile(out)
			line := strings.NewReplacer(w.root, "<root>", w.sandbox, "<sandbox>", filepath.Base(w.rt.executable), "<tmt>").
				Replace(strings.TrimSpace(string(text)))
			line = builtInPane.ReplaceAllString(ids.ReplaceAllString(line, "<id>"), "<pty-pane>")
			line = liveStart.ReplaceAllString(livePID.ReplaceAllString(line, `"$1":0`), `"$1":"<start>"`)
			got = append(got, fmt.Sprintf("%s -> %s %s", strings.Join(command, " "), status, line))
		}
		answers[w.rt.name] = got
	})
	for _, line := range answers["go"] {
		t.Logf("go: %s", line)
	}
	// Run 47668033796: native unbinds from a member's own pane.
	if !strings.HasPrefix(answers["go"][1], "unbind --json -> 0 ") {
		t.Errorf("Go in a built-in member pane: unbind must succeed: %q", answers["go"])
	}
	// Go's whoami adds callerKind (#7421), which the native oracle predates.
	for _, row := range answers["go"] {
		if strings.HasPrefix(row, "whoami --json -> 0 ") && !strings.HasSuffix(row, `,"callerKind":"agent"}`) {
			t.Errorf("Go whoami in a built-in member pane must report callerKind agent: %q", row)
		}
	}
	goRows := strings.Join(answers["go"], "\n")
	if native, ok := answers["native"]; ok && strings.Join(native, "\n") != strings.ReplaceAll(goRows, `,"callerKind":"agent"`, "") {
		t.Fatalf("built-in member pane name, whoami and unbind\n    go: %q\nnative: %q", answers["go"], native)
	}
}
