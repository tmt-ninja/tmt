//go:build nativecompat && (darwin || linux)

package exthooks

import (
	"os"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native runs a hook through /usr/bin/env with TMT_HOOK_DELIVERY=1 and
// TMT_EXECUTABLE added to the caller's environment (extension_hooks.rs
// :299-303): TMT_HOME is the caller's or absent.
func TestChildKeepsTheCallersHomeAsNative(t *testing.T) {
	root := home.Root{Dir: "/resolved-by-this-process"}
	homeOf := func() []string {
		t.Helper()
		spec, err := hookProcess(root, "/core/tmt", "/ext/tmt-x", "observe")
		if err != nil {
			t.Fatal(err)
		}
		env := spec.Env
		return slices.DeleteFunc(env, func(entry string) bool { return len(entry) < 9 || entry[:9] != "TMT_HOME=" })
	}
	t.Setenv("TMT_HOME", "/the-callers")
	if got := homeOf(); !slices.Equal(got, []string{"TMT_HOME=/the-callers"}) {
		t.Errorf("caller with TMT_HOME: child has %v", got)
	}
	if err := os.Unsetenv("TMT_HOME"); err != nil {
		t.Fatal(err)
	}
	if got := homeOf(); len(got) != 0 {
		t.Errorf("caller without TMT_HOME: child has %v", got)
	}
}
