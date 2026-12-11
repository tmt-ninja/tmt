package release

import (
	"math"
	"testing"
)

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

func TestAdmitNativeCLISchemasRequiresAllEvidence(t *testing.T) {
	known := uint32(48)
	higherLocal := uint32(49)
	outOfRange := uint32(math.MaxInt32 + 1)
	valid := []NativeDatabaseSchema{{Domain: "tmt-core-db", Version: &known}}
	for _, test := range []struct {
		name     string
		evidence []NativeDatabaseSchema
	}{
		{name: "missing domain"},
		{name: "missing version", evidence: []NativeDatabaseSchema{{Domain: "tmt-core-db"}}},
		{name: "wrong domain", evidence: []NativeDatabaseSchema{{Domain: "other-db", Version: &known}}},
		{name: "extra domain", evidence: []NativeDatabaseSchema{valid[0], {Domain: "other-db", Version: &known}}},
		{name: "duplicate domain", evidence: []NativeDatabaseSchema{valid[0], valid[0]}},
		{name: "version exceeds int32", evidence: []NativeDatabaseSchema{{Domain: "tmt-core-db", Version: &outOfRange}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			for index, role := range []string{"candidate", "latest alpha", "local"} {
				t.Run(role, func(t *testing.T) {
					evidence := [3][]NativeDatabaseSchema{
						valid, valid, {{Domain: "tmt-core-db", Version: &higherLocal}},
					}
					evidence[index] = test.evidence
					for _, optedIn := range []bool{false, true} {
						got, err := AdmitNativeCLISchemas(evidence[0], evidence[1], evidence[2], optedIn)
						const want = "Candidate, latest alpha and local application schemas must all be known."
						if got != (NativeSchemaAdmission{}) || err == nil || err.Error() != want {
							t.Fatalf("opt-in %t: admission = %+v, %v, want zero, %q", optedIn, got, err, want)
						}
					}
				})
			}
		})
	}
}

func TestAdmitNativeCLISchemasPolicy(t *testing.T) {
	const (
		ahead     = "The candidate schema is ahead of the latest alpha; explicit schema-ahead consent is required."
		downgrade = "The selected application schema is older than local data; wait for a compatible release."
	)
	schema := func(version uint32) []NativeDatabaseSchema {
		return []NativeDatabaseSchema{{Domain: "tmt-core-db", Version: &version}}
	}
	for _, test := range []struct {
		name      string
		values    NativeSchemaAdmission
		wantAhead bool
		fail      string
	}{
		{name: "same versions", values: NativeSchemaAdmission{Candidate: 49, LatestAlpha: 49, Local: 49}},
		{name: "return to compatible alpha", values: NativeSchemaAdmission{Candidate: 48, LatestAlpha: 48, Local: 47}},
		{name: "older than alpha and compatible locally", values: NativeSchemaAdmission{Candidate: 48, LatestAlpha: 49, Local: 48}},
		{name: "ahead needs consent", values: NativeSchemaAdmission{Candidate: 49, LatestAlpha: 48, Local: 48}, fail: ahead},
		{name: "ahead with consent", values: NativeSchemaAdmission{Candidate: 49, LatestAlpha: 48, Local: 48, OptedIn: true}, wantAhead: true},
		{name: "downgrade takes precedence over missing consent", values: NativeSchemaAdmission{Candidate: 49, LatestAlpha: 48, Local: 50}, fail: downgrade},
		{name: "downgrade with consent", values: NativeSchemaAdmission{Candidate: 49, LatestAlpha: 48, Local: 50, OptedIn: true}, fail: downgrade},
		{name: "zero is known"},
		{name: "int32 ceiling", values: NativeSchemaAdmission{Candidate: math.MaxInt32, LatestAlpha: math.MaxInt32, Local: math.MaxInt32}},
	} {
		t.Run(test.name, func(t *testing.T) {
			v := test.values
			got, err := AdmitNativeCLISchemas(schema(v.Candidate), schema(v.LatestAlpha), schema(v.Local), v.OptedIn)
			if test.fail != "" {
				if got != (NativeSchemaAdmission{}) || err == nil || err.Error() != test.fail {
					t.Fatalf("admission = %+v, %v, want zero, %q", got, err, test.fail)
				}
				return
			}
			if got != v || got.AheadOfAlpha() != test.wantAhead || err != nil {
				t.Fatalf("admission = %+v (ahead %t), %v, want %+v (ahead %t)", got, got.AheadOfAlpha(), err, v, test.wantAhead)
			}
		})
	}
}
