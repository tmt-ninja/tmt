//go:build !nativecompat

package home

import (
	"slices"
	"testing"
)

// The isolated build's root is not native's: a child is always given this
// root explicitly and never falls back to the native one.
func TestChildEnvPinsTheIsolatedRoot(t *testing.T) {
	child := ChildEnv([]string{"TMT_HOME=/callers", EnvHome + "=/callers", "PATH=/bin"}, Root{Dir: "/resolved"})
	want := []string{"PATH=/bin", "TMT_HOME=/resolved", EnvHome + "=/resolved", EnvCompanionRoot + "=/resolved"}
	if !slices.Equal(child, want) {
		t.Errorf("child %v, want %v", child, want)
	}
}
