//go:build nativecompat

package cli

import "testing"

// The merged build already reads the native root: import-native is not one
// of its commands, so `tmt import-native` stays what native makes of it.
func TestImportNativeIsNotACommandOfTheNativeCompatibleBuild(t *testing.T) {
	if grammar.child("import-native") != nil {
		t.Fatal("the nativecompat grammar has import-native")
	}
	if _, ok := helpPages["import-native"]; ok {
		t.Fatal("the nativecompat help has an import-native page")
	}
}
