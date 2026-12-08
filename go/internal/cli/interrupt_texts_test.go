package cli

import (
	"context"
	"fmt"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Native's upgrade has one sentence for an interrupt before activation,
// "Native update interrupted." (native_upgrade_command.rs :86-95), told as
// the failure's message and, for NATIVE_UPGRADE_FAILED, its cause (:149-156,
// failure_document :694-703), with status 130.
func TestUpgradeInterruptedSaysNativeSentence(t *testing.T) {
	for _, err := range []error{context.Canceled, fmt.Errorf("read the release: %w", context.Canceled)} {
		report := failedUpgrade(err)
		if report.exitStatus != 130 || report.failure.Code != "NATIVE_UPGRADE_FAILED" ||
			report.failure.Message != "Native update interrupted." || report.failure.Cause != "Native update interrupted." {
			t.Errorf("%v: status %d, %+v", err, report.exitStatus, *report.failure)
		}
	}
}

// Native's extension install checks an interrupt before activation and says
// "Extension installation interrupted before activation." with the
// inspection advice and status 130 (extension_install_command.rs :211-219,
// :248-256, install.rs :50; repair.rs :17 says "repair").
func TestExtensionInstallInterruptedSaysNativeSentence(t *testing.T) {
	advice := " Inspect with: " + flavor.Binary + " extension ls"
	for _, row := range []struct {
		repair bool
		want   string
	}{
		{false, "Extension installation interrupted before activation." + advice},
		{true, "Extension repair interrupted before activation." + advice},
	} {
		failure := extensionInstallFailure("EXTENSION_INSTALL_FAILED", install.LocalExtensionInstallation{},
			fmt.Errorf("stage the release: %w", context.Canceled), row.repair)
		if failure.Message != row.want || failure.Status != 130 {
			t.Errorf("repair=%v: %q status %d", row.repair, failure.Message, failure.Status)
		}
	}
}
