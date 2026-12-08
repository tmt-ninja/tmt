package release

import (
	"context"
	"errors"
	"testing"
)

// Native select_upgrade (tmt-core native_install.rs :163-204) parses --to as
// any SemVer and then asks the channel (plan_numeric_version :300-302,
// Channel::accepts :72-80: stable = no pre-release, alpha = the first
// pre-release identifier is "alpha"). The index's canonical grammar
// (X.Y.Z or X.Y.Z-alpha.N) is discovery's check, after the selection.
func TestNativeUpgradeSelectionTakesAnySemVer(t *testing.T) {
	stable := NativeInstalledVersion{Version: "1.2.3", Channel: NativeStable}
	alpha := NativeInstalledVersion{Version: "1.2.3-alpha.1", Channel: NativeAlpha}
	const selection, channel = "Select a valid exact version or unpin, not both.", "The selected version does not belong to the selected channel."
	for _, row := range []struct {
		name    string
		current NativeInstalledVersion
		channel NativeChannel
		exact   string
		want    string
	}{
		{"another pre-release on stable", stable, "", "1.2.4-beta.1", channel},
		{"another pre-release on alpha", alpha, "", "1.2.4-beta.1", channel},
		{"alpha without a number", alpha, "", "1.2.4-alpha", ""},
		{"alpha with two numbers", alpha, "", "1.2.4-alpha.1.2", ""},
		{"alpha with a word", alpha, "", "1.2.4-alpha.x", ""},
		{"alphabet is not alpha", alpha, "", "1.2.4-alphabet.1", channel},
		{"an alpha on stable", stable, "", "1.2.4-alpha.1", channel},
		{"a stable on alpha", alpha, "", "1.2.4", channel},
		{"a stable from alpha with the channel", alpha, NativeStable, "1.2.4", ""},
		{"build metadata", stable, "", "1.2.4+build", ""},
		{"a v prefix", stable, "", "v1.2.4", selection},
		{"two numbers", stable, "", "1.2", selection},
		{"a leading zero", stable, "", "1.02.4", selection},
		{"an empty pre-release identifier", alpha, "", "1.2.4-alpha..1", selection},
		{"a leading zero in a numeric identifier", alpha, "", "1.2.4-alpha.01", selection},
		{"empty build metadata", stable, "", "1.2.4+", selection},
		{"a downgrade", stable, "", "1.2.2", "Native installation does not permit a version downgrade."},
		{"a downgrade by pre-release order", alpha, "", "1.2.3-alpha", "Native installation does not permit a version downgrade."},
		{"numeric identifiers order as numbers", NativeInstalledVersion{Version: "1.2.3-alpha.9", Channel: NativeAlpha}, "", "1.2.3-alpha.10", ""},
		{"a longer pre-release is later", alpha, "", "1.2.3-alpha.1.0", ""},
		{"build metadata alone", stable, "", "1.2.3+other", "Build metadata alone cannot select a different installed release."},
		{"a number over the index's bound", stable, "", "1.2.9007199254740993", ""},
	} {
		t.Run(row.name, func(t *testing.T) {
			selected, err := SelectNativeUpgrade(row.current, row.channel, row.exact, false)
			got := ""
			if err != nil {
				got = err.Error()
			}
			if got != row.want {
				t.Fatalf("SelectNativeUpgrade(--to %s) = %q, want %q", row.exact, got, row.want)
			}
			if err == nil && selected.Exact != row.exact {
				t.Fatalf("selected %q", selected.Exact)
			}
		})
	}
	// InstalledVersion::validate (:90-102) asks the same channel rule.
	for version, channel := range map[string]NativeChannel{"1.2.3-alpha": NativeAlpha, "1.2.3-alpha.x.7": NativeAlpha, "1.2.3+build": NativeStable} {
		if err := (NativeInstalledVersion{Version: version, Channel: channel}).Validate(); err != nil {
			t.Errorf("installed %s on %s: %v", version, channel, err)
		}
	}
	for version, channel := range map[string]NativeChannel{"1.2.3-beta.1": NativeAlpha, "1.2.3-alpha.1": NativeStable, "1.2.3": NativeAlpha} {
		if err := (NativeInstalledVersion{Version: version, Channel: channel}).Validate(); err == nil || err.Error() != "Installed version, channel and pin disagree." {
			t.Errorf("installed %s on %s: %v", version, channel, err)
		}
	}
}

// What the selection lets through and nobody published is refused by
// discovery before any fetch, as native release.rs selected_record :216
// (canonical_version) does.
func TestNativeDiscoveryRefusesANonCanonicalExactVersionBeforeAnyFetch(t *testing.T) {
	source := &NativeSource{get: func(context.Context, string, string, int, nativeDownloadObserver) ([]byte, error) {
		t.Error("discovery fetched for a version the index cannot hold")
		return nil, errors.New("unreachable")
	}}
	for exact, channel := range map[string]NativeChannel{
		"1.2.4-alpha": NativeAlpha, "1.2.4-alpha.1.2": NativeAlpha, "1.2.4-alpha.x": NativeAlpha,
		"1.2.4+build": NativeStable, "1.2.9007199254740993": NativeStable,
	} {
		_, err := source.Metadata(t.Context(), channel, exact, shapesTarget)
		if err == nil || err.Error() != "Release index requires a canonical stable or alpha version." {
			t.Errorf("Metadata(--to %s) = %v", exact, err)
		}
	}
}
