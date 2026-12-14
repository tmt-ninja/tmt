package remotecmd

import (
	"strings"
	"testing"
)

func TestInvalidOptionsNeverDiscoverCore(t *testing.T) {
	for _, line := range []string{
		"launch", "launch / --json", "open / /", "open --json --json", "restart --open",
		"diagnostics --since 0s", "diagnostics --since 25h", "diagnostics --since 18446744073709551615m",
		"settings open", "settings unknown on", "members rename alice", "members machines", "members remove-machine", "members revoke alice --grant-revision 1",
		"pair --hold", "pair --agents id", "pair --talk --agents", "pair --open --no-open", "approve", "cancel id id",
	} {
		t.Run(line, func(t *testing.T) {
			if _, err := parseCommand(strings.Fields(line)); err == nil {
				t.Fatal("accepted invalid command")
			}
		})
	}
}

func TestPairingExpiryBoundedAtCandidateTime(t *testing.T) {
	for _, bad := range []string{"", "0s", "01m", "-1h", "1w", "18446744073709551615d"} {
		if _, err := expiry(bad, 0); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, err := expiry("1s", 1<<53-1000); err == nil {
		t.Error("accepted unsafe timestamp")
	}
	for raw, ms := range map[string]uint64{"1s": 1000, "2m": 120000, "1h": 3600000, "7d": 604800000} {
		got, err := expiry(raw, 123)
		if err != nil || got == nil || *got != ms+123 {
			t.Errorf("%s: %v %v", raw, got, err)
		}
	}
}
