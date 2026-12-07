package invoke

import (
	"os"
	"testing"
)

// Native core_executable.rs select for Core: a declared Core wins and is set
// once. Undeclared, this executable is selected and an inherited
// TMT_EXECUTABLE, absolute or not, is ignored.
func TestCoreExecutableSelectsLikeNative(t *testing.T) {
	t.Cleanup(func() { declaredCore.Store(nil) })
	declaredCore.Store(nil)
	current, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, inherited := range []string{"", "relative/tmt", "/untrusted/tmt"} {
		t.Setenv("TMT_EXECUTABLE", inherited)
		if got, err := CoreExecutable(); err != nil || got != current {
			t.Fatalf("inherited %q: core = %q (%v), want %q", inherited, got, err, current)
		}
	}
	DeclareCore("/opt/bin/tmux-team")
	DeclareCore("/later/tmt")
	if got, err := CoreExecutable(); err != nil || got != "/opt/bin/tmux-team" {
		t.Fatalf("declared core = %q (%v)", got, err)
	}
}
