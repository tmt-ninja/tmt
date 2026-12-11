package install

import (
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

func TestNativeUninstallPlanKeepsForeignCommandAndDefaultData(t *testing.T) {
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(prefix, "bin")
	if err := os.Mkdir(bin, 0700); err != nil {
		t.Fatal(err)
	}
	launcher := filepath.Join(bin, flavor.Binary)
	original := []byte("foreign file")
	if err := os.WriteFile(launcher, original, 0755); err != nil {
		t.Fatal(err)
	}
	data := home.Root{Dir: filepath.Join(t.TempDir(), flavor.Binary)}
	if err := os.Mkdir(data.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanNativeUninstall(launcher, prefix, t.TempDir(), data, false)
	if err != nil || len(plan.Entries) != 0 || len(plan.Kept) != 1 || plan.Kept[0].Path != launcher ||
		plan.Kept[0].Reason != "it is not TMT's command" || plan.Data != data.Dir || !plan.DataExists {
		t.Fatalf("foreign plan = %+v (%v)", plan, err)
	}
	after, err := os.ReadFile(launcher)
	if err != nil || sha256.Sum256(after) != sha256.Sum256(original) {
		t.Fatalf("foreign command changed: %q (%v)", after, err)
	}
	if _, err := os.Lstat(data.Dir); err != nil {
		t.Fatalf("default uninstall changed data: %v", err)
	}
}

func TestNativeUninstallPlanRequiresExactPurgeRoot(t *testing.T) {
	prefix := t.TempDir()
	executable := filepath.Join(prefix, "no-program")
	data := home.Root{Dir: filepath.Join(t.TempDir(), flavor.Binary)}
	if err := os.Mkdir(data.Dir, 0700); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanNativeUninstall(executable, prefix, t.TempDir(), data, true)
	if err != nil || len(plan.Entries) != 1 || plan.Entries[0] != (NativeUninstallEntry{Path: data.Dir, Kind: "data"}) {
		t.Fatalf("exact purge plan = %+v (%v)", plan, err)
	}
	alias := home.Root{Dir: filepath.Join(t.TempDir(), flavor.Binary)}
	if err := os.Symlink(data.Dir, alias.Dir); err != nil {
		t.Fatal(err)
	}
	if got, err := PlanNativeUninstall(executable, prefix, t.TempDir(), alias, true); err == nil || len(got.Entries) != 0 {
		t.Fatalf("symlink purge plan = %+v (%v)", got, err)
	}
	foreign := home.Root{Dir: t.TempDir()}
	if got, err := PlanNativeUninstall(executable, prefix, t.TempDir(), foreign, true); err == nil || len(got.Entries) != 0 {
		t.Fatalf("foreign root purge plan = %+v (%v)", got, err)
	}
	if _, err := os.Lstat(data.Dir); err != nil {
		t.Fatalf("read-only purge plan changed data: %v", err)
	}
}

func TestNativeUninstallApplyRefusesSwappedDataDirectory(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (uninstall): they write provider or installation state, so they run only in GitHub Actions")
	}
	prefix := t.TempDir()
	root := filepath.Join(t.TempDir(), flavor.Binary)
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanNativeUninstall(filepath.Join(prefix, "absent"), prefix, t.TempDir(), home.Root{Dir: root}, true)
	if err != nil {
		t.Fatal(err)
	}
	old := root + "-retained"
	if err := os.Rename(root, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	foreign := filepath.Join(root, "foreign")
	if err := os.WriteFile(foreign, []byte("foreign contents"), 0600); err != nil {
		t.Fatal(err)
	}
	if result, err := plan.Apply(t.Context()); err == nil || result.Deleted || len(result.Removed) != 0 {
		t.Fatalf("stale purge applied: %+v (%v)", result, err)
	}
	if data, err := os.ReadFile(foreign); err != nil || string(data) != "foreign contents" {
		t.Fatalf("replacement directory changed: %q (%v)", data, err)
	}
	if _, err := os.Stat(old); err != nil {
		t.Fatalf("planned directory changed: %v", err)
	}
}
