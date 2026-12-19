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
	calls := 0
	active := "/opt/bin/tmux-team"
	DeclareCore(func() string {
		calls++
		return active
	})
	DeclareCore(func() string { return "/later/tmt" })
	if calls != 0 {
		t.Fatal("declaration inspected the installation without a callback")
	}
	if got, err := CoreExecutable(); err != nil || got != active || calls != 1 {
		t.Fatalf("first callback = %q (%v), inspections = %d", got, err, calls)
	}
	active = "/replacement/tmt"
	if got, err := CoreExecutable(); err != nil || got != "/opt/bin/tmux-team" || calls != 1 {
		t.Fatalf("declared core = %q (%v), inspections = %d", got, err, calls)
	}
}

func TestPinCoreBeforeActivation(t *testing.T) {
	t.Cleanup(func() { declaredCore.Store(nil) })
	declaredCore.Store(nil)
	active := "/opt/bin/tmt"
	DeclareCore(func() string { return active })
	PinCore()
	active = "/old/release/tmt"
	if got, err := CoreExecutable(); err != nil || got != "/opt/bin/tmt" {
		t.Fatalf("callback after activation = %q (%v)", got, err)
	}
}
