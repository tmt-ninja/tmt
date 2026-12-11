package install

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// The status note for a provider with collection off names a command only
// where that command is accepted: the isolated flavor refuses every setup
// that writes, so its note must not carry one.
func TestSetupStatusUsageOffSuggestsOnlyAnAcceptedCommand(t *testing.T) {
	got := setupStatusUsageOff("claude")
	if flavor.NativeCompatible {
		if want := "claude: consumption collection is off; enable it with: " + flavor.Binary + " setup claude --usage"; got != want {
			t.Fatalf("merged note = %q, want native's %q", got, want)
		}
		return
	}
	if want := "claude: consumption collection is off; the isolated " + flavor.Binary +
		" build does not change provider settings, so it cannot be enabled here"; got != want {
		t.Fatalf("isolated note = %q, want %q", got, want)
	}
	if strings.Contains(got, " setup ") || strings.Contains(got, "--usage") {
		t.Fatalf("the isolated note suggests a refused command: %q", got)
	}
}
