package workspace

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native capture.rs admit_period: the built-in store admits one hook capture
// per period on time alone, a backwards clock admits a fresh attempt, and a
// malformed stamp is refused rather than overwritten.
func TestBuiltinHookCaptureAdmitsOncePerPeriod(t *testing.T) {
	root := home.Root{Dir: t.TempDir()}
	if err := ensureWorkspaceStore(root, builtinStoreKey); err != nil {
		t.Fatal(err)
	}
	store, err := openPublicationKey(root, builtinStoreKey)
	if err != nil {
		t.Fatal(err)
	}
	defer store.close()
	for _, step := range []struct {
		now  uint64
		want bool
	}{
		{100_000, true},
		{100_000 + capturePeriodMs - 1, false},
		{100_000 + capturePeriodMs, true},
		{50_000, true},
		{50_001, false},
	} {
		if got, err := store.admitPeriod(step.now); err != nil || got != step.want {
			t.Fatalf("admitPeriod(%d) = %t, %v, want %t", step.now, got, err, step.want)
		}
	}
	stamp := filepath.Join(root.Dir, "workspace", builtinStoreKey, captureAttemptFile)
	if err := os.WriteFile(stamp, []byte(`{"version":1,"attemptedAtMs":1,"extra":0}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := store.admitPeriod(200_000); err == nil || got {
		t.Fatalf("malformed stamp admitted: %t, %v", got, err)
	}
}
