package release

import "testing"

func TestNativeUpgradeIntentBeforeDiscovery(t *testing.T) {
	current := NativeInstalledVersion{"5.0.0-alpha.2", NativeAlpha, "5.0.0-alpha.2"}
	for _, test := range []struct {
		name    string
		channel NativeChannel
		exact   string
		unpin   bool
		want    NativeUpgradeSelection
		fail    error
	}{
		{name: "pinned", want: NativeUpgradeSelection{Channel: NativeAlpha, SkippedPinned: true}},
		{name: "pinned channel switch", channel: NativeStable, fail: errNativePinned},
		{name: "unpin and exact", exact: "5.0.0-alpha.3", unpin: true, fail: errNativeUpgradeSelection},
		{name: "exact downgrade", exact: "5.0.0-alpha.1", fail: errNativeDowngrade},
		{name: "invalid exact", exact: "invalid", fail: errNativeUpgradeSelection},
		{name: "next exact", exact: "5.0.0-alpha.3", want: NativeUpgradeSelection{Channel: NativeAlpha, Exact: "5.0.0-alpha.3"}},
		{name: "unpin", unpin: true, want: NativeUpgradeSelection{Channel: NativeAlpha, unpin: true}},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := SelectNativeUpgrade(current, test.channel, test.exact, test.unpin)
			if got != test.want || err != test.fail {
				t.Fatalf("selection = %+v, %v, want %+v, %v", got, err, test.want, test.fail)
			}
		})
	}
}

func TestNativeUpgradeCandidatePolicy(t *testing.T) {
	for _, test := range []struct {
		name      string
		current   NativeInstalledVersion
		selection NativeUpgradeSelection
		candidate string
		want      NativeInstalledVersion
		fail      error
	}{
		{
			name:      "numeric alpha",
			current:   NativeInstalledVersion{"5.0.0-alpha.2", NativeAlpha, ""},
			selection: NativeUpgradeSelection{Channel: NativeAlpha},
			candidate: "5.0.0-alpha.10",
			want:      NativeInstalledVersion{"5.0.0-alpha.10", NativeAlpha, ""},
		},
		{
			name:      "lagging implicit channel",
			current:   NativeInstalledVersion{"5.0.0-alpha.10", NativeAlpha, ""},
			selection: NativeUpgradeSelection{Channel: NativeAlpha},
			candidate: "5.0.0-alpha.2",
			want:      NativeInstalledVersion{"5.0.0-alpha.10", NativeAlpha, ""},
		},
		{
			name:      "downgrade with unpin",
			current:   NativeInstalledVersion{"1.2.0", NativeStable, ""},
			selection: NativeUpgradeSelection{Channel: NativeStable, unpin: true},
			candidate: "1.1.9",
			fail:      errNativeDowngrade,
		},
		{
			name:      "preserved pin",
			current:   NativeInstalledVersion{"5.0.0-alpha.2", NativeAlpha, "5.0.0-alpha.2"},
			selection: NativeUpgradeSelection{Channel: NativeAlpha},
			candidate: "5.0.0-alpha.3",
			fail:      errNativePinned,
		},
		{
			name:      "same version pin",
			current:   NativeInstalledVersion{"1.2.3", NativeStable, ""},
			selection: NativeUpgradeSelection{Channel: NativeStable, Exact: "1.2.3"},
			candidate: "1.2.3",
			want:      NativeInstalledVersion{"1.2.3", NativeStable, "1.2.3"},
		},
		{
			name:      "same version unpin",
			current:   NativeInstalledVersion{"1.2.3", NativeStable, "1.2.3"},
			selection: NativeUpgradeSelection{Channel: NativeStable, unpin: true},
			candidate: "1.2.3",
			want:      NativeInstalledVersion{"1.2.3", NativeStable, ""},
		},
		{
			name:      "wrong channel",
			current:   NativeInstalledVersion{"1.2.3", NativeStable, ""},
			selection: NativeUpgradeSelection{Channel: NativeStable},
			candidate: "1.2.4-alpha.1",
			fail:      errNativeWrongChannel,
		},
		{
			name:      "build metadata alone",
			current:   NativeInstalledVersion{"1.2.3+one", NativeStable, ""},
			selection: NativeUpgradeSelection{Channel: NativeStable},
			candidate: "1.2.3+two",
			fail:      errNativeEqualPrecedence,
		},
		{
			name:      "invalid installed pin",
			current:   NativeInstalledVersion{"1.2.3", NativeStable, "1.2.4"},
			selection: NativeUpgradeSelection{Channel: NativeStable},
			candidate: "1.2.4",
			fail:      errNativeInstalledVersion,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := test.selection.Plan(test.current, test.candidate)
			if got != test.want || err != test.fail {
				t.Fatalf("plan = %+v, %v, want %+v, %v", got, err, test.want, test.fail)
			}
		})
	}
}
