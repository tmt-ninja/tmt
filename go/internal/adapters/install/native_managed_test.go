package install

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/process"
	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestNativeManagedInstallationRequiresActiveVerifiedGoBytes(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install, upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	prefix, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := "b28484aa-b05d-45ed-a4da-915f7d943cc6"
	namespace := filepath.Join(prefix, "lib", flavor.Binary)
	directory := filepath.Join(namespace, "releases", id)
	launcher := filepath.Join(prefix, "bin", flavor.Binary)
	executable := filepath.Join(directory, flavor.Binary)
	for _, dir := range []string{directory, filepath.Dir(launcher)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, path string) {
		t.Helper()
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
	}
	write := func(name string, body []byte, perm os.FileMode) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(directory, name), body, perm); err != nil {
			t.Fatal(err)
		}
	}
	link(filepath.Join("..", "lib", flavor.Binary, "current", flavor.Binary), launcher)
	pointer := filepath.Join(namespace, "current")
	link(filepath.Join("releases", id), pointer)
	buildNativeManagedFixture(t, executable, "1.2.3-alpha.4")
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	pin := "1.2.3-alpha.4"
	receipt := nativeInstallReceipt{
		SchemaVersion: 1, ReleaseID: id, Prefix: prefix,
		Version: pin, Channel: release.NativeAlpha, PinnedVersion: []byte(fmt.Sprintf("%q", pin)),
		Archive: "tmt-cli-" + target + ".tar.gz", ArchiveSHA256: strings.Repeat("0", 64),
		Target: target, FileSHA256: map[string]string{}, Source: []byte(`"local-archive"`),
	}
	record := func() {
		t.Helper()
		body, err := json.Marshal(receipt)
		if err != nil {
			t.Fatal(err)
		}
		if receipt.PinnedVersion == nil {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(body, &fields); err != nil {
				t.Fatal(err)
			}
			delete(fields, "pinned_version")
			body, err = json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
		}
		write(nativeReceiptName, body, 0600)
	}
	executableBytes, err := os.ReadFile(executable)
	if err != nil {
		t.Fatal(err)
	}
	receipt.FileSHA256[flavor.Binary] = fmt.Sprintf("%x", sha256.Sum256(executableBytes))
	for _, name := range []string{"LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt"} {
		data := []byte("fixture " + name)
		write(name, data, 0644)
		receipt.FileSHA256[name] = fmt.Sprintf("%x", sha256.Sum256(data))
	}
	record()
	managed, err := ReadNativeInstallation(launcher)
	if err != nil || managed.Executable() != executable || managed.Target() != target ||
		managed.State() != (release.NativeInstalledVersion{Version: pin, Channel: release.NativeAlpha, PinnedVersion: pin}) {
		t.Fatalf("current managed release = %+v (%v)", managed, err)
	}
	if flavor.NativeCompatible {
		if audit, err := ReadNativeFormerReferences(executable); err != nil || audit != nil {
			t.Fatalf("absent former layout audit = %+v, %v", audit, err)
		}
		t.Run("former_layout_read_only", func(t *testing.T) {
			testFormerNativeLayoutInspection(t, receipt, executableBytes)
		})
	}
	if flavor.NativeCompatible && !flavor.Trial {
		t.Run("former_layout_activation", func(t *testing.T) {
			testFormerNativeActivation(t, receipt, executableBytes)
		})
		t.Run("former_layout_retirement", func(t *testing.T) {
			testFormerNativeRetirement(t, receipt, executable, executableBytes)
		})
	}
	uninstall, err := PlanNativeUninstall(executable, "", prefix, home.Root{Dir: filepath.Join(t.TempDir(), flavor.Binary)}, false)
	if err != nil || len(uninstall.Entries) != 2 ||
		uninstall.Entries[0] != (NativeUninstallEntry{Path: launcher, Kind: "command"}) ||
		uninstall.Entries[1] != (NativeUninstallEntry{Path: namespace, Kind: "files"}) {
		t.Fatalf("active uninstall plan = %+v (%v)", uninstall, err)
	}
	result := runNativeManagedFixture(t, launcher, "upgrade", "--json")
	var state struct {
		Changed       bool
		SkippedPinned bool
		Version       string
		PinnedVersion string
	}
	if err := json.Unmarshal(result.Stdout, &state); err != nil || state.Changed || !state.SkippedPinned ||
		state.Version != pin || state.PinnedVersion != pin {
		t.Fatalf("pinned upgrade response = %q (%v)", result.Stdout, err)
	}
	unmanaged := filepath.Join(prefix, flavor.Binary)
	link(executable, unmanaged)
	// Resolving an alias cannot supply publication authority for its own path.
	managed, err = ReadNativeInstallation(unmanaged)
	if err != nil || managed.Executable() != executable {
		t.Fatalf("alias resolved outside managed release: %+v (%v)", managed, err)
	}
	receipt.PinnedVersion = nil
	record()
	if _, err := ReadNativeInstallation(executable); err == nil || !strings.Contains(err.Error(), "Invalid installed pin") {
		t.Fatalf("missing pin admitted: %v", err)
	}
	receipt.PinnedVersion = []byte(fmt.Sprintf("%q", pin))
	record()
	if _, err := ReadNativeInstallation(os.Args[0]); !errors.Is(err, errNativeUpgradeUnmanaged) {
		t.Fatalf("unmanaged executable error = %v", err)
	}
	if err := os.Remove(pointer); err != nil {
		t.Fatal(err)
	}
	link("releases/6f48138e-c5a1-4235-b0e2-042a0d1ec405", pointer)
	if _, err := ReadNativeInstallation(executable); !errors.Is(err, errNativeUpgradeInactive) {
		t.Fatalf("inactive executable error = %v", err)
	}
	if err := os.Remove(pointer); err != nil {
		t.Fatal(err)
	}
	link(filepath.Join("releases", id), pointer)
	write("LICENSE", []byte("edited"), 0644)
	if _, err := ReadNativeInstallation(executable); err == nil || !strings.Contains(err.Error(), "file has changed") {
		t.Fatalf("changed inventory admitted: %v", err)
	}
	write("LICENSE", []byte("fixture LICENSE"), 0644)
	foreign := []byte("native or foreign executable")
	write(flavor.Binary, foreign, 0755)
	receipt.FileSHA256[flavor.Binary] = fmt.Sprintf("%x", sha256.Sum256(foreign))
	record()
	// Restated with the merged build's admission of an installed release by
	// its receipt (installedReleaseNeedsGoIdentity): there a non-Go
	// executable whose digest matches is admitted, as native admits it; the
	// isolated and trial flavors still refuse it with the same text.
	_, err = ReadNativeInstallation(executable)
	if installedReleaseNeedsGoIdentity() {
		if err == nil || !strings.Contains(err.Error(), "does not contain the TMT Go executable") {
			t.Fatalf("foreign executable admitted despite matching receipt digest: %v", err)
		}
	} else if err != nil {
		t.Fatalf("an installed executable whose receipt digest matches was refused: %v", err)
	}
}

// Native managed.rs::installed_layout prefers a current pointer and only
// falls back through an intact empty layout with exact known command links.
func testFormerNativeLayoutInspection(t *testing.T, original nativeInstallReceipt, binary []byte) {
	t.Helper()
	prefix := integrationPlanFixture(t)
	lib := filepath.Join(prefix, "lib")
	bin := filepath.Join(prefix, "bin")
	former := filepath.Join(lib, "tmux-team")
	current := filepath.Join(lib, "tmt")
	receipt := original
	receipt.Prefix = prefix
	receipt.FileSHA256 = maps.Clone(original.FileSHA256)
	companion := []byte("private companion")
	receipt.FileSHA256["tmt-driver-herdr"] = fmt.Sprintf("%x", sha256.Sum256(companion))
	formerTarget := filepath.Join("..", "lib", "tmux-team", "current", "tmt")
	newTarget := nativeManagedLinkTarget()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	stage := func(namespace string) string {
		t.Helper()
		dir := filepath.Join(namespace, "releases", receipt.ReleaseID)
		for _, name := range []string{"LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt"} {
			writeIntegrationFixture(t, filepath.Join(dir, name), []byte("fixture "+name))
		}
		executable := filepath.Join(dir, "tmt")
		writeIntegrationFixture(t, executable, binary)
		must(os.Chmod(executable, 0755))
		writeIntegrationFixture(t, filepath.Join(dir, "tmt-driver-herdr"), companion)
		must(os.Chmod(filepath.Join(dir, "tmt-driver-herdr"), 0755))
		raw, err := json.Marshal(receipt)
		must(err)
		writeIntegrationFixture(t, filepath.Join(dir, nativeReceiptName), raw)
		must(os.Symlink(filepath.Join("releases", receipt.ReleaseID), filepath.Join(namespace, "current")))
		return executable
	}
	must(os.MkdirAll(bin, 0700))
	for _, name := range []string{"tmt", "tmux-team"} {
		must(os.Symlink(formerTarget, filepath.Join(bin, name)))
	}
	oldExecutable := stage(former)
	prove := func(name, executable string, accepted bool) {
		t.Helper()
		t.Run(name, func(t *testing.T) {
			before := snapshotNativeInspection(t, prefix)
			managed, err := InspectNativeInstallation(executable)
			if accepted {
				resolved, resolveErr := filepath.EvalSymlinks(executable)
				if err != nil || resolveErr != nil || managed.Executable() != resolved ||
					managed.State().Version != receipt.Version || managed.Launcher() != filepath.Join(bin, "tmt") {
					t.Fatalf("admitted release = %+v (%v), resolved=%s (%v)", managed, err, resolved, resolveErr)
				}
			} else if err == nil {
				t.Fatalf("unexpected admission: %+v", managed)
			}
			// Native core_executable::callback_executable: companions of the
			// active managed release call its stable launcher, any other
			// executable keeps its own path.
			want := executable
			if accepted {
				want = filepath.Join(bin, "tmt")
			}
			if got := CallbackExecutable(executable); got != want {
				t.Fatalf("callback executable = %q, want %q", got, want)
			}
			path, digest, err := ReadActiveNativeCompanion(executable, "tmt-driver-herdr")
			if accepted {
				want := filepath.Join(filepath.Dir(managed.Executable()), "tmt-driver-herdr")
				if err != nil || path != want || digest != receipt.FileSHA256["tmt-driver-herdr"] {
					t.Fatalf("companion = %q %q (%v)", path, digest, err)
				}
			} else if err == nil || path != "" || digest != "" {
				t.Fatalf("unexpected companion = %q %q (%v)", path, digest, err)
			}
			if after := snapshotNativeInspection(t, prefix); !maps.Equal(before, after) {
				t.Fatal("read-only admission changed the private installation")
			}
		})
	}
	prove("former_only", filepath.Join(bin, "tmt"), true)
	if _, err := ReadNativeInstallation(oldExecutable); !errors.Is(err, errNativeUpgradeUnmanaged) {
		t.Fatalf("publication admitted former layout: %v", err)
	}
	must(os.Symlink(former, current))
	prove("linked_replacement", oldExecutable, false)
	must(os.Remove(current))
	must(os.Mkdir(current, 0700))
	prove("missing_releases", oldExecutable, false)
	must(os.Mkdir(filepath.Join(current, "releases"), 0700))
	prove("intact_empty_replacement", oldExecutable, true)
	oldNotice := filepath.Join(filepath.Dir(oldExecutable), "LICENSE")
	writeIntegrationFixture(t, oldNotice, []byte("edited former"))
	prove("damaged_former_payload", oldExecutable, false)
	writeIntegrationFixture(t, oldNotice, []byte("fixture LICENSE"))
	alias := filepath.Join(bin, "tmux-team")
	must(os.Remove(alias))
	must(os.Symlink(newTarget, alias))
	prove("dangling_new_command", oldExecutable, false)
	must(os.Remove(alias))
	must(os.Symlink(formerTarget, alias))
	writeIntegrationFixture(t, filepath.Join(current, "current"), []byte("foreign pointer"))
	prove("damaged_current_pointer", oldExecutable, false)
	must(os.Remove(filepath.Join(current, "current")))
	newExecutable := stage(current)
	prove("current_precedes_former", oldExecutable, false)
	prove("current_with_former_links", newExecutable, true)
}

type nativeInspectionEntry struct {
	mode fs.FileMode
	data string
}

func snapshotNativeInspection(t *testing.T, prefix string) map[string]nativeInspectionEntry {
	t.Helper()
	entries := make(map[string]nativeInspectionEntry)
	if err := filepath.WalkDir(prefix, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		snapshot := nativeInspectionEntry{mode: info.Mode()}
		switch {
		case info.Mode().IsRegular():
			body, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			snapshot.data = fmt.Sprintf("%x", sha256.Sum256(body))
		case info.Mode()&os.ModeSymlink != 0:
			snapshot.data, err = os.Readlink(path)
			if err != nil {
				return err
			}
		}
		entries[path] = snapshot
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return entries
}

func buildNativeManagedFixture(t *testing.T, executable, version string) {
	t.Helper()
	module, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"build", "-o", executable, "-ldflags", "-X github.com/tmt-ninja/tmt/go/internal/cli.Version=" + version}
	if flavor.NativeCompatible {
		args = append(args, "-tags", "nativecompat")
	}
	args = append(args, "./cmd/tmt-go")
	result, err := (process.Runner{}).Run(t.Context(), ports.ProcessSpec{
		Path: filepath.Join(runtime.GOROOT(), "bin", "go"), Args: args, Dir: module,
		Env: clitest.FixtureCompilerEnvironment(), Timeout: 50 * time.Second, MaxOut: 256 << 10,
	})
	if err != nil || result.ExitCode != 0 {
		t.Fatalf("build fixture: %v status %d, %s %s", err, result.ExitCode, result.Stdout, result.Stderr)
	}
}

func runNativeManagedFixture(t *testing.T, executable string, args ...string) ports.Bounded {
	t.Helper()
	result := invokeNativeManagedFixture(t, executable, "", args...)
	if result.ExitCode != 0 || len(result.Stderr) != 0 {
		t.Fatalf("Go fixture %v: status %d, %s %s", args, result.ExitCode, result.Stdout, result.Stderr)
	}
	return result
}

func invokeNativeManagedFixture(t *testing.T, executable, data string, args ...string) ports.Bounded {
	t.Helper()
	return invokeNativeManagedFixtureInput(t, executable, data, nil, args...)
}

func invokeNativeManagedFixtureInput(t *testing.T, executable, data string, input []byte, args ...string) ports.Bounded {
	t.Helper()
	scratch := t.TempDir()
	if data == "" {
		data = filepath.Join(scratch, flavor.Binary)
	}
	native := filepath.Join(scratch, "native")
	if flavor.NativeCompatible {
		native = data
	}
	env := []string{
		"HOME=" + scratch, "TMUX_TMPDIR=" + scratch, "PATH=" + filepath.Dir(executable) + ":/usr/bin:/bin",
		"TMT_HOME=" + native, "TMT_GO_HOME=" + data,
		"XDG_CONFIG_HOME=" + filepath.Join(scratch, "config"), "XDG_DATA_HOME=" + filepath.Join(scratch, "data"),
		"XDG_STATE_HOME=" + filepath.Join(scratch, "state"), "XDG_CACHE_HOME=" + filepath.Join(scratch, "cache"),
		"HTTPS_PROXY=http://127.0.0.1:1", "HTTP_PROXY=http://127.0.0.1:1",
	}
	result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
		Path: executable, Args: args, Dir: scratch, Env: env, Stdin: input, Timeout: 8 * time.Second, MaxOut: 16 << 10,
	})
	if err != nil || result.Truncated {
		t.Fatalf("Go fixture %v: status %d, %s %s (%v)", args, result.ExitCode, result.Stdout, result.Stderr, err)
	}
	return result
}
