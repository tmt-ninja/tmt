//go:build nativecompat

package home

import (
	"slices"
	"testing"
)

// Native gives an extension command only TMT_EXECUTABLE besides the caller's
// environment (extension_command.rs :69-78), a hook the same two names
// (extension_hooks.rs :299-303) and tick's api child nothing at all
// (tick/port.rs :86-97): TMT_HOME is the caller's or absent, never a root
// this process resolved.
func TestChildEnvIsTheCallersAsNative(t *testing.T) {
	root := Root{Dir: "/resolved"}
	for _, caller := range [][]string{
		{"TMT_HOME=/callers", "PATH=/bin"},
		{"TMT_HOME=", "PATH=/bin"},
		{"PATH=/bin"},
	} {
		if child := ChildEnv(caller, root); !slices.Equal(child, caller) {
			t.Errorf("caller %v: child %v", caller, child)
		}
	}
}
