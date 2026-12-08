package cli

import (
	"context"
	"fmt"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Native's upgrade checkpoint returns "Extension update interrupted before
// activation." (list_upgrade.rs :148) and failure() appends the Inspect
// suffix (extension_install_command.rs :211-219), so a row of the apply
// worker carries that sentence, never the cancellation's own text.
func TestInterruptedExtensionUpgradeRowSaysNativeSentence(t *testing.T) {
	want := "Extension update interrupted before activation. Inspect with: " + flavor.Binary + " extension ls"
	for _, err := range []error{context.Canceled, fmt.Errorf("acquire: %w", context.Canceled)} {
		failure := describeExtensionUpgradeApplyError("ops", err)
		if failure.Code != "EXTENSION_UPGRADE_FAILED" || failure.Message != want || failure.Suggestion != "" {
			t.Errorf("%v: %+v", err, failure)
		}
	}
}
