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
		if got, err := store.admitPeriod(step.now, false); err != nil || got != step.want {
			t.Fatalf("admitPeriod(%d) = %t, %v, want %t", step.now, got, err, step.want)
		}
	}
	stamp := filepath.Join(root.Dir, "workspace", builtinStoreKey, captureAttemptFile)
	if err := os.WriteFile(stamp, []byte(`{"version":1,"attemptedAtMs":1,"extra":0}`), 0600); err != nil {
		t.Fatal(err)
	}
	if got, err := store.admitPeriod(200_000, false); err == nil || got {
		t.Fatalf("malformed stamp admitted: %t, %v", got, err)
	}
}

// Native admit_period decodes the stamp after json_document::parse
// (capture.rs:118, json_document.rs:6): a whole number written as a float or
// with an exponent is that integer, and a number outside binary64 is null,
// which no field accepts.
func TestBuiltinHookCaptureStampReadsNumbersAsJavaScriptDoes(t *testing.T) {
	for _, row := range []struct {
		name, stamp string
		now         uint64
		admitted    bool
		refused     bool
	}{
		{"float version", `{"version":1.0,"attemptedAtMs":100000}`, 100_000 + capturePeriodMs, true, false},
		{"exponent version", `{"version":1e0,"attemptedAtMs":100000}`, 100_000 + capturePeriodMs, true, false},
		{"float time", `{"version":1,"attemptedAtMs":100000.0}`, 100_000 + capturePeriodMs, true, false},
		{"exponent time inside the period", `{"version":1,"attemptedAtMs":1e5}`, 100_000 + capturePeriodMs - 1, false, false},
		{"exponent time", `{"version":1,"attemptedAtMs":1e5}`, 100_000 + capturePeriodMs, true, false},
		{"version past binary64", `{"version":1e400,"attemptedAtMs":100000}`, 200_000, false, true},
		{"time past binary64", `{"version":1,"attemptedAtMs":1e400}`, 200_000, false, true},
		{"fraction time", `{"version":1,"attemptedAtMs":100000.5}`, 200_000, false, true},
	} {
		t.Run(row.name, func(t *testing.T) {
			root := home.Root{Dir: t.TempDir()}
			if err := ensureWorkspaceStore(root, builtinStoreKey); err != nil {
				t.Fatal(err)
			}
			store, err := openPublicationKey(root, builtinStoreKey)
			if err != nil {
				t.Fatal(err)
			}
			defer store.close()
			stamp := filepath.Join(root.Dir, "workspace", builtinStoreKey, captureAttemptFile)
			if err := os.WriteFile(stamp, []byte(row.stamp), 0600); err != nil {
				t.Fatal(err)
			}
			got, err := store.admitPeriod(row.now, false)
			if got != row.admitted || (err != nil) != row.refused {
				t.Fatalf("admitPeriod = %t, %v; want admitted %t, refused %t", got, err, row.admitted, row.refused)
			}
		})
	}
}
