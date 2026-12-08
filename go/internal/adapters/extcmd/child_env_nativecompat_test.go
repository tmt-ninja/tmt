//go:build nativecompat && (darwin || linux)

package extcmd

import (
	"os"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native execs an extension command with the caller's environment and
// TMT_EXECUTABLE (extension_command.rs :69-78): TMT_HOME is the caller's or
// absent, never the root this process resolved.
func TestChildKeepsTheCallersHomeAsNative(t *testing.T) {
	root := home.Root{Dir: "/resolved-by-this-process"}
	homeOf := func() []string {
		t.Helper()
		env, err := Environment(root)
		if err != nil {
			t.Fatal(err)
		}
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
