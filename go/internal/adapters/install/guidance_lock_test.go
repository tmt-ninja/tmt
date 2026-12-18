package install

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/sys"
)

// TestHeldSkillInstallLockMatchesNative holds the skill installation lock as
// another installer would and compares the refusal with native install's
// (files.rs lock over file_lock.rs exclusive). Nothing is published.
func TestHeldSkillInstallLockMatchesNative(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install): they write provider or installation state, so they run only in GitHub Actions")
	}
	hold := func(t *testing.T, state string) {
		t.Helper()
		if err := os.Mkdir(state, 0700); err != nil {
			t.Fatal(err)
		}
		lock, err := os.OpenFile(filepath.Join(state, "skill-install.lock"), os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lock.Close() })
		if held, err := sys.TryLockExclusive(lock); err != nil || !held {
			t.Fatalf("the fixture could not hold the lock: %t (%v)", held, err)
		}
	}
	world := t.TempDir()
	state, target := filepath.Join(world, "go"), filepath.Join(world, "go", "skills")
	hold(t, state)
	_, err := InstallPrivateGuidance(home.Root{Dir: state}, target)
	const want = "Skill installation failed: Cannot acquire the skill installation lock: Cannot acquire publication lock; another installer may be running: "
	if err == nil || len(err.Error()) <= len(want) || err.Error()[:len(want)] != want {
		t.Fatalf("held lock refusal = %v", err)
	}
	if _, statErr := os.Lstat(target); !os.IsNotExist(statErr) {
		t.Fatalf("a refused installation published: %v", statErr)
	}
	t.Logf("go: %v", err)
}
