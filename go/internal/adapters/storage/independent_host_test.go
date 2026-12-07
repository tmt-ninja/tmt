package storage

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// The writers of an independent Claude or Codex hook serve a tmux pane and an
// approved external host's pane; the built-in PTY host keeps its launched
// paths and an external binding without a pane incarnation is not a pane.
func TestIndependentHookHostIsTmuxOrAnExternalPane(t *testing.T) {
	start := "pane-start"
	for _, row := range []struct {
		name        string
		host        string
		incarnation *string
		want        bool
	}{
		{"tmux", "tmux", &start, true},
		{"tmux without an incarnation", "tmux", nil, true},
		{"external host pane", "herdr", &start, true},
		{"external host without a pane incarnation", "herdr", nil, false},
		{"built-in PTY", "pty", &start, false},
		{"no host", "", &start, false},
	} {
		t.Run(row.name, func(t *testing.T) {
			binding := core.Binding{Server: core.ServerEvidence{Host: row.host}, PaneIncarnation: row.incarnation}
			if got := independentHookHost(&binding); got != row.want {
				t.Fatalf("independentHookHost = %t, want %t", got, row.want)
			}
		})
	}
}
