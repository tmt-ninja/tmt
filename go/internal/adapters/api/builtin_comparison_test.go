//go:build !nativecompat

package api

import "testing"

// Two independent standalone cases in each of the five loaded rounds.
// Keep the historical test, its launcher and its cleanup untouched.
func TestBuiltinComparisonFirst(t *testing.T) {
	TestUnmanagedBuiltInMemberHeldDigestCheckMatchesNative(t)
}

func TestBuiltinComparisonSecond(t *testing.T) {
	TestUnmanagedBuiltInMemberHeldDigestCheckMatchesNative(t)
}
