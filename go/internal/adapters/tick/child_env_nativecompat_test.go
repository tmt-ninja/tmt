//go:build nativecompat && (darwin || linux)

package tick

import (
	"os"
	"slices"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native starts tick's api child and the Digest command with the caller's
// environment unchanged (tick/port.rs :86-97, clock.rs :25-32).
func TestChildKeepsTheCallersHomeAsNative(t *testing.T) {
	root := home.Root{Dir: "/resolved-by-this-process"}
	homeOf := func() []string {
		t.Helper()
		env := childEnv(root)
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
