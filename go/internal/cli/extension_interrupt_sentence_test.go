package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/install"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native's upgrade checkpoint returns "Extension update interrupted before
// activation." (list_upgrade.rs :148) and failure() appends the Inspect
// suffix (extension_install_command.rs :211-219), so a row of the apply
// worker carries that sentence, never the cancellation's own text. The
// worker documents name "tmt" in every flavor.
func TestInterruptedExtensionUpgradeRowSaysNativeSentence(t *testing.T) {
	const want = "Extension update interrupted before activation. Inspect with: tmt extension ls"
	for _, err := range []error{context.Canceled, fmt.Errorf("acquire: %w", context.Canceled)} {
		failure := describeExtensionUpgradeApplyError("ops", err)
		if failure.Code != "EXTENSION_UPGRADE_FAILED" || failure.Message != want || failure.Suggestion != "" {
			t.Errorf("%v: %+v", err, failure)
		}
	}
}

// Native builds a skill settlement's failures with failure(), which appends
// the Inspect suffix to the cause (skills.rs :172-173 for an owner registry
// that cannot be read). The entry names its own command.
func TestUnreadableOwnerRegistryWarningCarriesTheInspectSuffix(t *testing.T) {
	suffix := " Inspect with: tmt-go extension ls"
	if flavor.NativeCompatible {
		suffix = " Inspect with: tmt extension ls"
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "skill-owners.json"), []byte("{not json"), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := publishExtensionSkills(filepath.Join(dir, "prefix"), "ops", home.Root{Dir: dir}, dir,
		install.LocalExtensionInstallation{}, true)
	if err != nil || result.warning == nil || result.warning.Code != "EXTENSION_SKILLS_FAILED" {
		t.Fatalf("result = %+v, %v", result, err)
	}
	cause, found := strings.CutSuffix(result.warning.Message, suffix)
	if !found || !strings.HasSuffix(cause, "Invalid skill owner registry; preserve it for inspection.") {
		t.Fatalf("warning = %q", result.warning.Message)
	}
}

// failure() answers a CLI-required cause and a repair-required one before it
// appends the suffix (extension_install_command.rs :200-210).
func TestReleaseSkillsFailureKeepsNativeEarlierCases(t *testing.T) {
	plain := releaseSkillsFailure(errors.New("receipt unreadable"))
	if plain.Code != "EXTENSION_INSTALLATION_INVALID" || plain.Message != "receipt unreadable"+extensionInspectSuffix() || plain.Suggestion != "" {
		t.Errorf("plain = %+v", plain)
	}
	required := releaseSkillsFailure(fmt.Errorf("read: %w", &install.LocalExtensionCLIRequired{}))
	if required.Code != "EXTENSION_INSTALLATION_INVALID" || strings.Contains(required.Message, "Inspect with") ||
		required.Suggestion != flavor.Binary+" upgrade" {
		t.Errorf("CLI required = %+v", required)
	}
}
