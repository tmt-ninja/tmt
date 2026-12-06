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

	results := map[string]string{}
	for _, tc := range []struct{ flavor, executable, rootKey string }{
		{"go", "", flavor.EnvHome},
		{"native", os.Getenv("TMT_GO_PARITY_NATIVE"), "TMT_HOME"},
	} {
		if tc.flavor == "native" && (tc.executable == "" || !flavor.NativeCompatible) {
			continue
		}
		private := filepath.Join(world, tc.flavor)
		home, bin, root := filepath.Join(private, "home"), filepath.Join(private, "bin"), filepath.Join(private, "state")
		for _, dir := range []string{home, bin} {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		// A real file, not a symlink, at the same place in both arms: the hooks
		// name the launcher, and a symlink would leave that path to how each
		// runtime resolves its own executable.
		tmt := filepath.Join(bin, "tmt")
		if tc.flavor == "go" {
			buildPrivateFixture(t, ctx, tmt, "../../cmd/tmt-go")
		} else if data, err := os.ReadFile(tc.executable); err != nil {
			t.Fatal(err)
		} else if err := os.WriteFile(tmt, data, 0o700); err != nil {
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
		env := []string{"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"), tc.rootKey + "=" + root}
		launch := "exec env " + strings.Join(shellWords(env), " ") + " " + shellWord(tmt) + " run codex-recipient " +
			shellWord(fake) + " /h/recipient.mjs /b/tmt /r/log - codex - >" + shellWord(filepath.Join(private, "launch.log")) + " 2>&1"
		server.Run("respawn-pane", "-k", "-t", pane, launch)
		// Bounded readiness: the fake renames its record into place once written.
		var argv []byte
		for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			var err error
			if argv, err = os.ReadFile(record); err == nil {
				break
			} else if !errors.Is(err, os.ErrNotExist) {
				t.Fatal(err)
			}
			if time.Now().After(deadline) {
				log, _ := os.ReadFile(filepath.Join(private, "launch.log"))
				t.Fatalf("%s launch never reached the provider: %s", tc.flavor, log)
			}
		}
		results[tc.flavor] = strings.ReplaceAll(string(argv), private, "<private>")
	}

	// Native's order, checked on the Go arm even when no native oracle is present.
	observer := func(args string) string {
		return `{"hooks"=[{"type"="command","command"="'<private>/bin/tmt' ` + args + `","timeout"=3}]}`
	}
	hooks := `hooks={"SessionStart"=[` + observer("__hook codex") + `],"SessionEnd"=[` + observer("__hook codex") +
		`],"UserPromptSubmit"=[` + observer("__hook codex") + `],"Stop"=[` + observer("__hook codex --activity-only") + `,` +
		observer("__digest-hook codex --discover-launch") + `],"Interrupt"=[` + observer("__hook codex") + `]}`
	want := strings.Join([]string{"--no-daemon", "--add-dir", "<private>/state", "/h/recipient.mjs", "/b/tmt", "/r/log", "-", "codex", "-", "-c", hooks}, "\n") + "\n"
	if results["go"] != want {
		t.Fatalf("Go fresh managed Codex argv:\n%s\nwant native order:\n%s", results["go"], want)
	}
	if native, ok := results["native"]; ok && native != results["go"] {
		t.Fatalf("fresh managed Codex argv differs:\ngo:\n%s\nnative:\n%s", results["go"], native)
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
