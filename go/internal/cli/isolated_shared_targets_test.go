package cli

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// TestIsolatedInstallAndSetupLeaveSharedTargets covers what the isolated
// flavor may still do next to a native installation: install an extension
// into an explicit prefix, read the setup status, and record the per-launch
// Pi consent. None of them may write a provider directory, a shared skill
// target or anything else outside the flavor's own root and that prefix, and
// the extension install leaves no skill ledger behind.
func TestIsolatedInstallAndSetupLeaveSharedTargets(t *testing.T) {
	if flavor.NativeCompatible {
		t.Skip("the merged build owns the shared targets")
	}
	build := cachedFixtureBuild(t.Context(), "../../cmd/tmt")
	if build.err != nil {
		t.Fatal(build.err)
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	env := installProviderFixture(t, world)
	root := filepath.Join(world, "isolated")
	setPairedInstallFixtureRoot(env, root, false)
	prefix := env["PREFIX"]
	// What a native installation would have put in the shared places.
	shared := map[string]string{
		filepath.Join(env["CLAUDE_CONFIG_DIR"], "settings.json"):                   "{\"theme\":\"dark\"}\n",
		filepath.Join(env["CLAUDE_CONFIG_DIR"], "skills", "tmt", "SKILL.md"):       "native's skill\n",
		filepath.Join(env["HOME"], ".agents", "skills", "tmt", "SKILL.md"):         "native's shared skill\n",
		filepath.Join(env["CODEX_HOME"], "hooks.json"):                             "{}\n",
		filepath.Join(env["PI_CODING_AGENT_DIR"], "extensions", "tmt", "index.js"): "// native's Pi extension\n",
		filepath.Join(env["TMT_HOME"], "skill-owners.json"):                        "{\"version\":1,\"owners\":{}}",
	}
	for path, body := range shared {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported archive target")
	}
	name := "tmt-ops-" + target + ".tar.gz"
	manifest, archive := privateExtensionArchive(t, "ops", name, target, "1.2.3-alpha.4", "",
		map[string]string{"skills/ops-test/SKILL.md": "private bundled skill\n"})
	inputs := filepath.Join(world, "inputs")
	if err := os.Mkdir(inputs, 0700); err != nil {
		t.Fatal(err)
	}
	manifestPath, archivePath := filepath.Join(inputs, "manifest.json"), filepath.Join(inputs, name)
	for path, body := range map[string][]byte{manifestPath: manifest, archivePath: archive} {
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	// The signed record is an input, so it exists before the state is snapshotted.
	clitest.SignArchiveRecord(archivePath, manifestPath)
	var child []string
	for key, value := range env {
		child = append(child, key+"="+value)
	}
	slices.Sort(child)
	child = append(child, "NO_COLOR=1", "LC_ALL=C")
	outside := func() map[string]installFixtureEntry {
		entries := snapshotInstallFixture(t, world)
		for path := range entries {
			for _, own := range []string{root, prefix} {
				if path == own || strings.HasPrefix(path, own+string(filepath.Separator)) {
					delete(entries, path)
				}
			}
		}
		return entries
	}
	before := outside()
	for _, row := range []struct {
		name string
		args []string
	}{
		{"extension install on an explicit prefix", []string{"extension", "install", "ops", "--prefix", prefix,
			"--archive", archivePath, "--manifest", manifestPath, "--yes", "--json"}},
		{"setup status", []string{"setup", "--status", "--json"}},
		{"per-launch Pi consent", []string{"setup", "pi", "--yes", "--json"}},
	} {
		result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
			Path: build.path, Args: row.args, Dir: world, Env: child, Timeout: 60 * time.Second, MaxOut: 256 << 10,
		})
		if err != nil || result.Truncated || result.ExitCode != 0 {
			t.Fatalf("%s: %v, exit %d, stdout %q stderr %q", row.name, err, result.ExitCode, result.Stdout, result.Stderr)
		}
		t.Logf("ISOLATED_SHARED_TARGETS %s: %s", row.name, strings.ReplaceAll(strings.TrimSpace(string(result.Stdout)), world, "<world>"))
		after := outside()
		var changed []string
		for path, entry := range after {
			if previous, existed := before[path]; !existed || previous != entry {
				changed = append(changed, strings.TrimPrefix(path, world))
			}
		}
		for path := range before {
			if _, kept := after[path]; !kept {
				changed = append(changed, "removed "+strings.TrimPrefix(path, world))
			}
		}
		slices.Sort(changed)
		if len(changed) != 0 {
			t.Errorf("%s changed outside the isolated root and prefix: %q", row.name, changed)
		}
	}
	if _, err := os.Lstat(filepath.Join(prefix, "lib", "tmt-ops")); err != nil {
		t.Errorf("the extension was not installed into the prefix: %v", err)
	}
	// The isolated install publishes no skills, so it keeps no ledger.
	for _, name := range []string{"skill-owners.json", "skill-install.lock"} {
		if _, err := os.Lstat(filepath.Join(root, name)); !os.IsNotExist(err) {
			t.Errorf("the isolated root holds %s: %v", name, err)
		}
	}
}
