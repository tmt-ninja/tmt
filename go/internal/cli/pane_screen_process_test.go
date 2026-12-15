package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Ported: reads a bound pane with its colors, and names a missing identity or
// pane. `pane.screen` is called through the public API, as an extension
// would: `tmt screen <file>` dispatches to a tmt-screen command on PATH.
func TestPaneScreenProcessLiveHost(t *testing.T) {
	t.Parallel()
	forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
		scenario := w.providerScenario()
		bin := filepath.Join(w.sandbox, "screen-bin")
		reader := filepath.Join(bin, "tmt-screen")
		writeFixture(t, reader, "#!/bin/sh\nexec \"$TMT_EXECUTABLE\" api < \"$1\"\n")
		if err := os.Chmod(reader, 0700); err != nil {
			t.Fatal(err)
		}
		caller := scenario.owner()
		caller.env["PATH"] = bin + string(os.PathListSeparator) + caller.env["PATH"]
		sequence := 0
		read := func(input map[string]any) (int, map[string]any) {
			t.Helper()
			sequence++
			file := filepath.Join(w.sandbox, fmt.Sprintf("screen-%d.json", sequence))
			data, err := json.Marshal(map[string]any{"version": 1, "operation": "pane.screen", "input": input})
			if err != nil {
				t.Fatal(err)
			}
			writeFixture(t, file, string(data))
			result := caller.run("screen", file)
			return result.ExitCode, jsonObject(t, string(result.Stdout))
		}
		shell := scenario.shell()
		bound := scenario.callerIn(shell).jsonCommand("name", "ScreenPeer")["id"].(string)
		scenario.server.Run("send-keys", "-t", shell, "-l", `printf '\033[31mred\033[0m shown\n'`)
		scenario.server.Run("send-keys", "-t", shell, "Enter")
		deadline := time.Now().Add(15 * time.Second)
		var screen map[string]any
		for screen == nil {
			code, doc := read(map[string]any{"identityId": bound})
			if code != 0 {
				t.Fatalf("pane.screen %d %v", code, doc)
			}
			if text, _ := doc["text"].(string); strings.Contains(text, "\x1b[31mred") {
				screen = doc
			} else if time.Now().After(deadline) {
				t.Fatalf("no colored output: %v", doc)
			} else {
				time.Sleep(100 * time.Millisecond)
			}
		}
		requireSubset(t, screen, map[string]any{"identityId": bound, "host": "tmux", "format": "ansi"})
		if !strings.Contains(screen["text"].(string), "shown") {
			t.Fatalf("screen %v", screen)
		}
		errorOf := func(input map[string]any) any {
			t.Helper()
			code, doc := read(input)
			if code != 1 {
				t.Fatalf("pane.screen %v: %d %v", input, code, doc)
			}
			return field(doc, "error.code")
		}
		if got := errorOf(map[string]any{"identityId": "22222222-2222-4222-8222-222222222222"}); got != "NAME_NOT_FOUND" {
			t.Fatalf("missing identity %v", got)
		}
		unbound := caller.jsonCommand("identity", "create", "NoPane")["identity"].(map[string]any)["id"].(string)
		if got := errorOf(map[string]any{"identityId": unbound}); got != "PANE_NOT_FOUND" {
			t.Fatalf("unbound identity %v", got)
		}
		if got := errorOf(map[string]any{"identityId": bound, "lines": 5}); got != "API_INPUT_INVALID" {
			t.Fatalf("lines input %v", got)
		}
		scenario.server.Run("kill-pane", "-t", shell)
		if got := errorOf(map[string]any{"identityId": bound}); got != "PANE_NOT_FOUND" {
			t.Fatalf("killed pane %v", got)
		}
	})
}
