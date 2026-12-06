//go:build darwin || linux

package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/test/tmuxtest"
)

// A fresh managed Codex launch hands the provider native's exact argv: native
// prepare_managed_launch puts --no-daemon and then the state root first, and the
// invocation hook override keeps native's insertion order (serde_json
// preserve_order: type, command, timeout). The provider is a private fake that
// records its argv; colab-parity's Codex Ask case found the Go order reversed.
func TestFreshManagedCodexArgvMatchesNative(t *testing.T) {
	server := tmuxtest.Start(t)
	world := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	pane := strings.TrimSpace(server.Run("display-message", "-p", "-t", "t:", "#{pane_id}"))
	goBinary := filepath.Join(world, flavor.Binary)
	buildPrivateFixture(t, ctx, goBinary, "../../cmd/tmt-go")

	// A caller's own -c hooks table whose events and keys are out of sorted
	// order: native keeps both in source order (toml_edit, serde_json
	// preserve_order) and appends Core's observers after them.
	const caller = `hooks={Stop=[{hooks=[{type="command",timeout=7,command="/caller/stop"}]}],` +
		`PreToolUse=[{matcher="Bash",hooks=[{type="command",command="/caller/pre"}]}]}`
	for _, row := range []struct {
		name  string
		extra []string
	}{{"no caller hooks", nil}, {"caller hooks out of sorted order", []string{"-c", caller}}} {
		t.Run(row.name, func(t *testing.T) {
			results := map[string]string{}
			for _, tc := range []struct{ flavor, executable, rootKey string }{
				{"go", goBinary, flavor.EnvHome},
				{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME"},
			} {
				if tc.flavor == "native" && (tc.executable == "" || !flavor.NativeCompatible) {
					continue
				}
				results[tc.flavor] = freshCodexArgv(t, server, pane, filepath.Join(world, strings.ReplaceAll(row.name, " ", "-"), tc.flavor),
					tc.executable, tc.rootKey, row.extra)
			}

			// Native's bytes, checked on the Go arm even when no native oracle is present.
			want := func(launcher string) string {
				observer := func(args string) string {
					return `{"hooks"=[{"type"="command","command"="'` + launcher + `' ` + args + `","timeout"=3}]}`
				}
				lifecycle := `"SessionStart"=[` + observer("__hook codex") + `],"SessionEnd"=[` + observer("__hook codex") +
					`],"UserPromptSubmit"=[` + observer("__hook codex") + `]`
				stop := observer("__hook codex --activity-only") + `,` + observer("__digest-hook codex --discover-launch")
				hooks := `hooks={` + lifecycle + `,"Stop"=[` + stop + `],"Interrupt"=[` + observer("__hook codex") + `]}`
				if row.extra != nil {
					hooks = `hooks={"Stop"=[{"hooks"=[{"type"="command","timeout"=7,"command"="/caller/stop"}]},` + stop +
						`],"PreToolUse"=[{"matcher"="Bash","hooks"=[{"type"="command","command"="/caller/pre"}]}],` +
						lifecycle + `,"Interrupt"=[` + observer("__hook codex") + `]}`
				}
				args := append([]string{"--no-daemon", "--add-dir", "<private>/state"}, row.extra...)
				args = append(args, "/h/recipient.mjs", "/b/tmt", "/r/log", "-", "codex", "-", "-c", hooks)
				return strings.Join(args, "\n") + "\n"
			}
			// Which launcher path the hooks name is settled by the native comparison.
			if got := results["go"]; got != want("<private>/bin/tmt") && got != want("<target>") {
				t.Fatalf("Go fresh managed Codex argv:\n%s\nwant native bytes:\n%s", got, want("<target>"))
			}
			if native, ok := results["native"]; ok && native != results["go"] {
				t.Fatalf("fresh managed Codex argv differs:\ngo:\n%s\nnative:\n%s", results["go"], native)
			}
		})
	}
}

// freshCodexArgv launches a fresh managed Codex through one arm and returns the
// argv its private fake provider recorded, with that arm's paths named.
func freshCodexArgv(t *testing.T, server *tmuxtest.Server, pane, private, executable, rootKey string, extra []string) string {
	t.Helper()
	home, bin, root := filepath.Join(private, "home"), filepath.Join(private, "bin"), filepath.Join(private, "state")
	for _, dir := range []string{home, bin} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// Both arms launch through the same symlink. The hooks name the launcher as
	// each runtime resolves its own executable (native current_exe, Go
	// os.Executable), so the resolved target is named <target> and the pair
	// compares which of the two paths each writes.
	target, err := filepath.EvalSymlinks(executable)
	if err != nil {
		t.Fatal(err)
	}
	tmt := filepath.Join(bin, "tmt")
	if err := os.Symlink(executable, tmt); err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(private, "argv")
	fake := filepath.Join(private, "codex")
	if err := os.WriteFile(fake, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > "+shellWord(record)+".partial\nmv "+
		shellWord(record)+".partial "+shellWord(record)+"\nexec sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	// No provider setup: the invocation override then carries every observer,
	// so the pair also pins native's event order.
	env := []string{"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), rootKey + "=" + root}
	args := append(append([]string{fake}, extra...), "/h/recipient.mjs", "/b/tmt", "/r/log", "-", "codex", "-")
	launch := "exec env " + strings.Join(shellWords(env), " ") + " " + shellWord(tmt) + " run codex-recipient " +
		strings.Join(shellWords(args), " ") + " >" + shellWord(filepath.Join(private, "launch.log")) + " 2>&1"
	server.Run("respawn-pane", "-k", "-t", pane, launch)
	// Bounded readiness: the fake renames its record into place once written.
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		argv, err := os.ReadFile(record)
		if err == nil {
			return strings.ReplaceAll(strings.ReplaceAll(string(argv), target, "<target>"), private, "<private>")
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			log, _ := os.ReadFile(filepath.Join(private, "launch.log"))
			t.Fatalf("launch never reached the provider: %s", log)
		}
	}
}

func shellWord(value string) string { return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'" }

func shellWords(values []string) []string {
	words := make([]string, len(values))
	for i, value := range values {
		words[i] = shellWord(value)
	}
	return words
}
