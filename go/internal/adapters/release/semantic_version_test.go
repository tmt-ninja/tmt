package release

import "testing"

// The semver crate's order: precedence (SemVer 2.0.0 section 11), then
// build metadata for its total order.
func TestSemanticVersionOrder(t *testing.T) {
	ascending := []string{
		"1.0.0-0", "1.0.0-9", "1.0.0-10", "1.0.0-a", "1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.1.0",
		"1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2", "1.0.0-beta.11", "1.0.0-rc.1", "1.0.0",
		"1.0.1", "1.1.0", "2.0.0", "2.0.18446744073709551615",
	}
	for i, low := range ascending {
		for j, high := range ascending {
			a, errA := ParseSemanticVersion(low)
			b, errB := ParseSemanticVersion(high)
			if errA != nil || errB != nil {
				t.Fatalf("%s, %s: %v, %v", low, high, errA, errB)
			}
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := a.Precedence(b); got != want {
				t.Errorf("%s against %s = %d, want %d", low, high, got, want)
			}
		}
	}
	// Build metadata takes no part in precedence and orders the total order:
	// none first, numeric by value then by length, numeric below text.
	builds := []string{"1.0.0", "1.0.0+1", "1.0.0+01", "1.0.0+2", "1.0.0+10", "1.0.0+a", "1.0.0+a.1", "1.0.0+b"}
	for i, low := range builds {
		for j, high := range builds {
			a, _ := ParseSemanticVersion(low)
			b, _ := ParseSemanticVersion(high)
			want := 0
			if i < j {
				want = -1
			} else if i > j {
				want = 1
			}
			if got := a.Compare(b); got != want || a.Precedence(b) != 0 {
				t.Errorf("%s against %s = %d (precedence %d), want %d", low, high, got, a.Precedence(b), want)
			}
		}
	}
}

// The semver crate's own words for what it refuses.
func TestSemanticVersionRefusals(t *testing.T) {
	for text, want := range map[string]string{
		"":                         "empty string, expected a semver version",
		"v1.2.3":                   `unexpected character 'v' while parsing major version number`,
		"1.2":                      "unexpected end of input while parsing minor version number",
		"1.2.":                     "unexpected end of input while parsing patch version number",
		"1.02.3":                   "invalid leading zero in minor version number",
		"1.2.18446744073709551616": "value of patch version number exceeds u64::MAX",
		"1.2.3-":                   "empty identifier segment in pre-release identifier",
		"1.2.3-alpha..1":           "empty identifier segment in pre-release identifier",
		"1.2.3-alpha.01":           "invalid leading zero in pre-release identifier",
		"1.2.3+":                   "empty identifier segment in build metadata",
		"1.2.3 ":                   `unexpected character ' ' after patch version number`,
		"1.2.3-alpha_1":            `unexpected character '_' after pre-release identifier`,
		"1.2.3+build/1":            `unexpected character '/' after build metadata`,
	} {
		if _, err := ParseSemanticVersion(text); err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %s", text, err, want)
		}
	}
	for _, text := range []string{"0.0.0", "1.2.3-0", "1.2.3-0a", "1.2.3--", "1.2.3-alpha.0", "1.2.3+001", "1.2.3-a.b+c.d", "1.2.3+-"} {
		if _, err := ParseSemanticVersion(text); err != nil {
			t.Errorf("%q: %v", text, err)
		}
	}
}
