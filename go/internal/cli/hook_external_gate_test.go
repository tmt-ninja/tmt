package cli

import "testing"

// An independent provider hook is served for a tmux pane or, with no tmux
// locator at all, for exactly one approved external host that the caller's
// variables name unambiguously (native for_verified_caller). Half a tmux
// locator, an unapproved host and an ambiguous one stay not handled.
func TestIndependentHookHostIsTmuxOrOneApprovedExternalHost(t *testing.T) {
	for _, row := range []struct {
		name          string
		tmux, pane    string
		host          string
		unambiguous   bool
		want, readsIt bool
	}{
		{"tmux pane", "/tmp/s,1,0", "%1", "", true, true, false},
		{"tmux pane beside an approved host (nested)", "/tmp/s,1,0", "%1", "fixture", true, true, false},
		{"socket without a pane", "/tmp/s,1,0", "", "fixture", true, false, false},
		{"pane without a socket", "", "%1", "fixture", true, false, false},
		{"no host at all", "", "", "", true, false, true},
		{"unapproved external host", "", "", "", true, false, true},
		{"ambiguous external hosts", "", "", "", false, false, true},
		{"ambiguous with a name", "", "", "fixture", false, false, true},
		{"one approved external host", "", "", "fixture", true, true, true},
	} {
		t.Run(row.name, func(t *testing.T) {
			read := false
			got := independentHostAdmitted(row.tmux, row.pane, func() (string, bool) {
				read = true
				return row.host, row.unambiguous
			})
			if got != row.want || read != row.readsIt {
				t.Fatalf("admitted %t (approvals read %t), want %t (read %t)", got, read, row.want, row.readsIt)
			}
		})
	}
}
