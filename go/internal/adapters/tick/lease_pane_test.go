//go:build darwin || linux

package tick

import (
	"strings"
	"testing"
)

// Native records the pane only when TMUX_PANE is usable and otherwise
// acquires the lease without one (tick/lease.rs :137-139: std::env::var, so
// UTF-8 only, then not empty, at most 128 bytes, no control character). An
// unusable value is not a refusal.
func TestLeasePaneDropsAnUnusableValueAsNative(t *testing.T) {
	for _, row := range []struct {
		name, value string
		kept        bool
	}{
		{"a pane", "%12", true},
		{"128 bytes", strings.Repeat("p", 128), true},
		{"empty", "", false},
		{"129 bytes", strings.Repeat("p", 129), false},
		{"a control character", "%1\n", false},
		{"not UTF-8", "%1\xff", false},
	} {
		pane := leasePane(row.value)
		if row.kept != (pane != nil) || pane != nil && *pane != row.value {
			t.Errorf("%s: %v", row.name, pane)
		}
		holder := Holder{SchemaVersion: 1, Token: leaseToken(), PID: 1, StartedAtMs: 1, HeartbeatAtMs: 1, ExpiresAtMs: 2, Mode: "run", Build: "0", Pane: pane}
		if !holder.valid() {
			t.Errorf("%s: the holder with this pane is refused; native acquires", row.name)
		}
	}
}
