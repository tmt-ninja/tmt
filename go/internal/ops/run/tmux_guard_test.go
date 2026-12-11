package run

import (
	"os"
	"testing"
)

// TestNoTestSeesTheHostTmux fails if TestMain stops clearing TMUX: with it
// set, copying and pane effects would reach the tmux server running the tests.
func TestNoTestSeesTheHostTmux(t *testing.T) {
	for _, name := range []string{"TMUX", "TMUX_PANE"} {
		if _, set := os.LookupEnv(name); set {
			t.Fatalf("%s is set while tests run; TestMain must unset it", name)
		}
	}
}
