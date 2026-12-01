package install

import (
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

func TestPublishedExtensionSelectionKeepsInstalledSemVerSeparate(t *testing.T) {
	const installed = "1.2.3-alpha.preview"
	version, ok := parseExtensionVersion(installed)
	if !ok {
		t.Fatal("fixture must admit the native installed version")
	}
	for _, tc := range []struct {
		name, exact, message string
		channel              release.NativeChannel
		pinned, unpin        bool
		skip                 bool
		pin                  ExtensionPinAction
	}{
		{name: "pinned implicit", pinned: true, skip: true},
		{name: "pinned explicit same channel", pinned: true, channel: release.NativeAlpha, skip: true},
		{name: "preserve latest"},
		{name: "clear pin", pinned: true, unpin: true, pin: ExtensionPinClear},
		{name: "pin candidate", pinned: true, exact: "1.2.4-alpha.1", pin: ExtensionPinCandidate},
		{name: "exact installed SemVer", exact: installed, pin: ExtensionPinCandidate},
		{name: "channel change while pinned", pinned: true, channel: release.NativeStable, message: "The installation is pinned; explicitly select a version or unpin it."},
		{name: "pin and unpin conflict", exact: installed, unpin: true, message: "Select a valid exact version or unpin, not both."},
		{name: "malformed version", exact: "not-semver", message: "Select a valid exact version or unpin, not both."},
		{name: "wrong channel", exact: "1.2.4", message: "The selected version does not belong to the selected channel."},
		{name: "lower precedence", exact: "1.2.3-alpha.99", message: "Native installation does not permit a version downgrade."},
		{name: "different build at equal precedence", exact: installed + "+different", message: "Build metadata alone cannot select a different installed release."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			receipt := installedExtensionReceipt{versionText: installed, channel: "alpha", version: version}
			if tc.pinned {
				pin := installed
				receipt.pinned = &pin
			}
			plan, err := selectPublishedExtensionVersion(receipt, tc.channel, tc.exact, tc.unpin)
			if tc.message != "" {
				if err == nil || err.Error() != tc.message {
					t.Fatalf("selection = %+v (%v), want %q", plan, err, tc.message)
				}
				return
			}
			if err != nil || plan.Channel != release.NativeAlpha || plan.Exact != tc.exact ||
				plan.SkippedPinned != tc.skip || plan.Pin != tc.pin {
				t.Fatalf("selection = %+v (%v)", plan, err)
			}
		})
	}
}
