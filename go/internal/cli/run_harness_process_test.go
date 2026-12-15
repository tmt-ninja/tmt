//go:build darwin || linux

package cli

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// fakeClaude puts an executable named claude with body first on the
// caller's PATH.
func fakeClaude(t *testing.T, caller *cliProcessWorld, body string) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "provider-bin")
	linkFixtureScript(t, filepath.Join(bin, "claude"), body)
	caller.env["PATH"] = bin + string(os.PathListSeparator) + caller.env["PATH"]
	return caller.env["PATH"]
}

// Ported: run harness cases that need no provider runtime
// (run-harness.e2e); the provider-runtime cases stay in TypeScript.
func TestRunHarnessProcess(t *testing.T) {
	t.Parallel()
	// Ported: cleans up a failed temporary automatic spawn but retains an
	// explicitly saved identity.
	t.Run("failed automatic spawn", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, _ := w.paneCaller()
			pane := caller.env["TMUX_PANE"]
			fakeClaude(t, caller, "#!/nonexistent-tmt-fixture-interpreter\n")
			failed := caller.run("run", "claude")
			stderr := string(failed.Stderr)
			if failed.ExitCode != 1 || !strings.Contains(stderr, "Could not start") {
				t.Fatalf("run %+v", failed)
			}
			names := 0
			for _, line := range strings.Split(stderr, "\n") {
				if strings.HasPrefix(line, w.binary+": Temporary name:") {
					names++
				}
			}
			if names != 1 {
				t.Fatalf("temporary name lines %d in %q", names, stderr)
			}
			retired := w.rows("SELECT lifetime, retired_at_ms FROM identities WHERE auto_named = 1")
			if len(retired) != 1 || retired[0]["lifetime"] != "temporary" || retired[0]["retired_at_ms"] == nil {
				t.Fatalf("auto-named %v", retired)
			}
			if rows := w.rows("SELECT id FROM bindings WHERE pane_id = '" + pane + "'"); len(rows) != 0 {
				t.Fatalf("bindings %v", rows)
			}
			if saved := caller.run("run", "--save", "claude"); saved.ExitCode != 1 {
				t.Fatalf("run --save %+v", saved)
			}
			kept := w.rows("SELECT id, name, lifetime FROM identities WHERE auto_named = 1 AND retired_at_ms IS NULL")
			if len(kept) != 1 || kept[0]["lifetime"] != "saved" || !regexp.MustCompile(`^claude-[0-9a-f]{12}$`).MatchString(kept[0]["name"].(string)) {
				t.Fatalf("saved %v", kept)
			}
			requireSubset(t, caller.jsonCommand("this", "Saved"), map[string]any{"id": kept[0]["id"], "lifetime": "saved"})
		})
	})

	// Ported: refuses runtime-name collisions and accepts the explicit
	// identity-command form.
	t.Run("runtime-name collision", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			base, server := w.paneCaller()
			base.jsonCommand("identity", "create", "claude")
			path := fakeClaude(t, base, "#!/bin/sh\nexit 17\n")
			pane, loop := w.runLoopPane(base, server, map[string]string{"PATH": path})
			for _, step := range []struct {
				label string
				args  []string
				code  string
			}{
				{"bare", []string{"run", "claude"}, "5"},
				{"flags", []string{"run", "claude", "--model", "anything"}, "5"},
				{"explicit", []string{"run", "claude", "claude"}, "17"},
			} {
				if code := loop.start(step.args...).wait(); code != step.code {
					t.Fatalf("%s: exit %s, want %s", step.label, code, step.code)
				}
			}
			text := server.Run("capture-pane", "-p", "-J", "-t", pane)
			for _, hint := range []string{w.binary + " run claude claude", w.binary + " run <new-name> claude"} {
				if !strings.Contains(text, hint) {
					t.Fatalf("pane lacks %q:\n%s", hint, text)
				}
			}
		})
	})
}
