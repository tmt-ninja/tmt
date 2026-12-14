package cli

import (
	"strings"
	"testing"
)

// Ported: capture numeric contract, the two cases that need no live agent.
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
}
