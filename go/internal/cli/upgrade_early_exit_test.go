package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

// Two of native's exits publish through publish() -> publish_products ->
// Notices::default() (tmt-cli native_upgrade_command.rs :487-510), with no
// prior versions, so summary.rs Component::of (:72-84) gives the failed Core
// row only its version. Every exit that goes through finish() keeps them.
func TestUpgradeEarlyExitsShowNoPriorVersionAsNative(t *testing.T) {
	report := func() upgradeReport {
		return upgradeReport{launcher: "/prefix/bin/" + flavor.Binary, state: release.NativeInstalledVersion{Version: "1.2.3"},
			changed: true, before: map[string]string{"cli": "1.2.2"}, repeat: flavor.Binary + " upgrade"}
	}
	account := func(r upgradeReport) string {
		t.Helper()
		var out bytes.Buffer
		if err := r.Human(&out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	const with, without = "1.2.2 → 1.2.3", "  1.2.3  "

	// An activation error that carries an activated report (:154-166).
	activated := report()
	activated.failActivated(errors.New("Activation moved the release and then failed."))
	if text := account(activated); strings.Contains(text, with) || !strings.Contains(text, without) || !strings.Contains(text, "failed") {
		t.Errorf("activation error: %q", text)
	}
	if !flavor.NativeCompatible {
		return
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	// An interrupt after activation and before the skill refresh (:183-196):
	// no worker is launched under a cancelled context.
	before := report()
	before.finishActivatedUpgrade(cancelled, nil, nil, "/prefix/bin/tmt", "/prefix/bin/tmt", nil)
	if text := account(before); before.failure == nil || before.exitStatus != 130 || before.skills != nil ||
		before.failure.Message != "Native binary installation completed; managed skill refresh was interrupted." ||
		strings.Contains(text, with) || !strings.Contains(text, without) {
		t.Errorf("interrupt before the refresh: %+v %q", before.failure, text)
	}
	// An interrupt during the refresh goes through finish() (:197-204) and
	// keeps the prior versions.
	during := report()
	during.skills = &upgradeSkillsReport{}
	during.failure = &upgradeFailure{Code: "NATIVE_UPGRADE_INTERRUPTED",
		Message: "Native binary installation completed; update was interrupted during managed skill refresh. Inspect the skill report."}
	during.exitStatus = 130
	if text := account(during); !strings.Contains(text, with) {
		t.Errorf("interrupt during the refresh lost the prior version: %q", text)
	}
}
