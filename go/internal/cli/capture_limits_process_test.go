package cli

import (
	"strings"
	"testing"
)

// Ported: capture numeric contract (capture-limits.e2e).
func TestCaptureLimitsProcess(t *testing.T) {
	t.Parallel()
	// Ported: reports invalid loaded config without touching tmux or rewriting its config.
	t.Run("invalid loaded config", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			config := `{"defaults":{"captureLines":"12junk"},"unrelated":true}`
			writeFixture(t, w.config, config)
			w.preflightError(1, "CONFIG_ERROR", "check", "missing")
			if got := string(mustRead(t, w.config)); got != config {
				t.Fatalf("config rewritten: %s", got)
			}
			w.requireNoDatabase()
			w.requireNoTmux()
		})
	})
	// Ported: rejects invalid counts before creating storage or invoking tmux.
	t.Run("invalid counts", func(t *testing.T) {
		forEachOfflineRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			for _, args := range [][]string{
				{"check", "%0", strings.Repeat("9", 400)},
				{"read", "%0", "--lines=2147483648"},
				{"--lines", "2147483648", "check", "%0", "0"},
			} {
				w.preflightError(1, "USAGE_ERROR", args...)
			}
			w.requireNoDatabase()
			w.requireNoTmux()
		})
	})
	// Ported: captures causal mock output at zero and the supported maximum
	// without changing binding.
	t.Run("live capture bounds", func(t *testing.T) {
		t.Parallel()
		forEachCLIRuntime(t, func(t *testing.T, w *cliProcessWorld) {
			caller, self, _ := w.agentWorld(nil)
			caller.jsonCommand("name", "CapturePeer")
			const message = "capture boundary response"
			talk := caller.jsonCommand("talk", "CapturePeer", message, "--timeout", "10")
			self.waitEvent("summary", talk["requestId"].(string))
			marker := w.paneMarker(self.server, self.pane)
			writeFixture(t, w.config, `{"defaults":{"captureLines":0}}`)
			for _, step := range []struct {
				args  []string
				lines float64
			}{{[]string{"check", "CapturePeer"}, 0}, {[]string{"read", "CapturePeer", "--lines=2147483647"}, 2147483647}} {
				captured := caller.jsonCommand(step.args...)
				if captured["lines"] != step.lines || !strings.Contains(captured["output"].(string), "mock-agent summary: "+message) {
					t.Fatalf("%q: %v", step.args, captured)
				}
			}
			if w.paneMarker(self.server, self.pane) != marker {
				t.Fatal("capture changed the binding")
			}
		})
	})
}
