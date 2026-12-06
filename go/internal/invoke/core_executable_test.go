package invoke

import (
	"os"
	"testing"
)

// Native core_executable.rs select: a declared Core wins over any inherited
// selection and is set once; otherwise an absolute inherited TMT_EXECUTABLE,
// and a relative one is ignored in favor of this executable.
func TestCoreExecutableSelectsLikeNative(t *testing.T) {
	t.Cleanup(func() { declaredCore.Store(nil) })
	declaredCore.Store(nil)
	current, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ inherited, want string }{
		{"", current},
		{"relative/tmt", current},
		{"/other/tmt", "/other/tmt"},
	} {
		t.Setenv("TMT_EXECUTABLE", tc.inherited)
		if got, err := CoreExecutable(); err != nil || got != tc.want {
			t.Fatalf("inherited %q: core = %q (%v), want %q", tc.inherited, got, err, tc.want)
		}
	}
	DeclareCore("/opt/bin/tmux-team")
	DeclareCore("/later/tmt")
	if got, err := CoreExecutable(); err != nil || got != "/opt/bin/tmux-team" {
		t.Fatalf("declared core = %q (%v)", got, err)
	}
}
