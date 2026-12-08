package install

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// Native's uninstall plan does not inspect the command links: it sorts
// each one by its own target and KEEPS a same-named command that is not
// TMT's (native_install/remove.rs plan_current_product_removal :127-160,
// used by remove_product :166-182, which calls no check_links). So a
// user's own bin/tmux-team beside a real installation is listed as kept
// and the rest is removed. The installation reader refuses that state for
// the callers that inspect; the plan keeps its own read.
func TestNativeUninstallPlanKeepsAForeignSecondCommandBesideAnInstallation(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("the merged build owns the shared prefix")
	}
	const current = "b28484aa-b05d-45ed-a4da-915f7d943cc6"
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stageUninstallRelease(t, prefix, "tmt", current)
	bin := filepath.Join(prefix, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	own, foreign := filepath.Join(bin, "tmt"), filepath.Join(bin, "tmux-team")
	if err := os.Symlink(nativeManagedLinkTarget(), own); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/usr/bin/true", foreign); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanNativeUninstall(filepath.Join(prefix, "absent"), prefix, t.TempDir(), home.Root{Dir: filepath.Join(t.TempDir(), "tmt")}, false)
	if err != nil {
		t.Fatalf("the plan was refused: %v", err)
	}
	kept, removed := false, map[string]bool{}
	for _, item := range plan.Kept {
		kept = kept || item.Path == foreign && item.Reason == "it is not TMT's command"
	}
	for _, item := range plan.Entries {
		removed[item.Path] = true
	}
	if !kept || removed[foreign] || !removed[own] || !removed[filepath.Join(prefix, "lib", "tmt")] {
		t.Fatalf("plan entries %+v\nkept %+v\nwant the foreign tmux-team kept and TMT's link and files removed", plan.Entries, plan.Kept)
	}
	if target, err := os.Readlink(foreign); err != nil || target != "/usr/bin/true" {
		t.Fatalf("the foreign command changed: %q, %v", target, err)
	}
	// The removal re-reads the installation twice; it must read it as the
	// plan did, or the foreign command it keeps would stop it.
	if err := confirmNativeRemoval(*plan.installation); err != nil {
		t.Fatalf("the removal's confirmation refused the planned installation: %v", err)
	}
}

// The same plan with a tmt link that still names the FORMER installation
// beside the current one: native lists that link for removal (remove.rs
// plan_current_product_removal :131-143). Go's plan stopped on it.
func TestNativeUninstallPlanRemovesAFormerCommandLinkBesideAnInstallation(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("the merged build owns the shared prefix")
	}
	const current = "b28484aa-b05d-45ed-a4da-915f7d943cc6"
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	stageUninstallRelease(t, prefix, "tmt", current)
	bin := filepath.Join(prefix, "bin")
	if err := os.MkdirAll(bin, 0700); err != nil {
		t.Fatal(err)
	}
	links := []string{filepath.Join(bin, "tmt"), filepath.Join(bin, "tmux-team")}
	for _, link := range links {
		if err := os.Symlink(nativeFormerLinkTarget(), link); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := PlanNativeUninstall(filepath.Join(prefix, "absent"), prefix, t.TempDir(), home.Root{Dir: filepath.Join(t.TempDir(), "tmt")}, false)
	if err != nil {
		t.Fatalf("the plan was refused: %v", err)
	}
	removed := map[string]bool{}
	for _, item := range plan.Entries {
		removed[item.Path] = true
	}
	if !removed[links[0]] || !removed[links[1]] || !removed[filepath.Join(prefix, "lib", "tmt")] {
		t.Fatalf("plan entries %+v\nkept %+v\nwant both former links and TMT's files removed", plan.Entries, plan.Kept)
	}
	if err := confirmNativeRemoval(*plan.installation); err != nil {
		t.Fatalf("the removal's confirmation refused the planned installation: %v", err)
	}
}
