//go:build (darwin || linux) && nativecompat && !trial

package install

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/ports"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

// The release pipeline's upgrade proof with the Go tmt as the installer:
// it installs the previous Rust CLI release pinned into a fresh prefix,
// upgrades from it to the Go release, and still refuses the downgrade back
// (#6938, rollback is tmt-lead's condition 3). A Rust executable for another
// CPU is refused before the prefix is opened.
func TestNativeInstallTakesTheRustCLIReleaseAndUpgradesFromIt(t *testing.T) {
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install, upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
	world, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target, supported := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !supported {
		t.Skip("native release target unavailable")
	}
	installer := filepath.Join(world, "fixture-tmt")
	if output, err := clitest.FixtureBuild(t.Context(), "-tags", "nativecompat", "-o", installer, "../../../cmd/tmt").CombinedOutput(); err != nil {
		t.Fatalf("build the Go installer: %v\n%s", err, output)
	}
	goExecutable, err := os.ReadFile(installer)
	if err != nil {
		t.Fatal(err)
	}
	other := map[string]string{"arm64": "amd64", "amd64": "arm64"}[runtime.GOARCH]
	rustArchive, rustManifest := offlineActivationArchive(t, world, "rust-cli", target, "1.2.2", "tmt-cli", "tmt",
		rustShapedCLI(runtime.GOOS, runtime.GOARCH), "rust")
	goArchive, goManifest := offlineActivationArchive(t, world, "go-cli", target, "1.2.3", "tmt-cli", "tmt", goExecutable, "go")
	foreignArchive, foreignManifest := offlineActivationArchive(t, world, "foreign-cli", target, "1.2.2", "tmt-cli", "tmt",
		rustShapedCLI(runtime.GOOS, other), "foreign")
	home := filepath.Join(world, "home")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home, "XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"CLAUDE_CONFIG_DIR=" + filepath.Join(home, ".claude"), "CODEX_HOME=" + filepath.Join(home, ".codex"),
		"TMT_HOME=" + filepath.Join(home, "core"), "TMT_GO_HOME=" + filepath.Join(home, "go-core")}
	prefix := filepath.Join(world, "prefix")
	install := func(archive, manifest string, flags ...string) (map[string]any, int) {
		t.Helper()
		args := append([]string{"__native-install", "--product", "cli", "--archive", archive, "--manifest", manifest,
			"--prefix", prefix, "--channel", "stable", "--json"}, flags...)
		result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
			Path: installer, Args: args, Dir: world, Timeout: 30 * time.Second, MaxOut: 16 << 10, Env: env,
		})
		if err != nil || result.Truncated {
			t.Fatalf("installer: %v (truncated=%v)", err, result.Truncated)
		}
		var report map[string]any
		if err := json.Unmarshal(result.Stdout, &report); err != nil {
			t.Fatalf("installer report %q %q: %v", result.Stdout, result.Stderr, err)
		}
		return report, result.ExitCode
	}
	active := func() []byte {
		t.Helper()
		body, err := os.ReadFile(filepath.Join(prefix, "bin", "tmt"))
		if err != nil {
			t.Fatal(err)
		}
		return body
	}

	if report, status := install(foreignArchive, foreignManifest, "--pin"); status != 1 ||
		!strings.Contains(failureMessage(report), "does not contain the TMT Go executable") {
		t.Fatalf("Rust CLI for another CPU = %d %v", status, report)
	}
	if _, err := os.Lstat(prefix); !os.IsNotExist(err) {
		t.Fatalf("refused archive opened the prefix: %v", err)
	}
	if report, status := install(rustArchive, rustManifest, "--pin"); status != 0 || report["changed"] != true || report["version"] != "1.2.2" {
		t.Fatalf("Rust CLI install = %d %v", status, report)
	}
	if !bytes.Equal(active(), rustShapedCLI(runtime.GOOS, runtime.GOARCH)) {
		t.Fatal("the active tmt is not the Rust CLI release")
	}
	if report, status := install(goArchive, goManifest, "--unpin"); status != 0 || report["changed"] != true || report["version"] != "1.2.3" {
		t.Fatalf("upgrade from the Rust CLI = %d %v", status, report)
	}
	if !bytes.Equal(active(), goExecutable) {
		t.Fatal("the active tmt is not the Go release")
	}
	if report, status := install(rustArchive, rustManifest, "--pin"); status != 1 || !strings.Contains(failureMessage(report), "downgrade") {
		t.Fatalf("downgrade to the Rust CLI = %d %v", status, report)
	}
	if !bytes.Equal(active(), goExecutable) {
		t.Fatal("a refused downgrade changed the active tmt")
	}
}

func failureMessage(report map[string]any) string {
	failure, _ := report["error"].(map[string]any)
	message, _ := failure["message"].(string)
	return message
}

// rustShapedCLI is release_test's rustShapedExecutable (an executable image
// without Go build information) for this package's archives.
func rustShapedCLI(goos, goarch string) []byte {
	var out bytes.Buffer
	le := binary.LittleEndian
	if goos == "darwin" {
		cpu := map[string]uint32{"arm64": 0x0100000c, "amd64": 0x01000007}[goarch]
		for _, word := range []uint32{0xfeedfacf, cpu, 0, 2, 0, 0, 0, 0} {
			_ = binary.Write(&out, le, word)
		}
		return out.Bytes()
	}
	out.Write([]byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	out.Write(make([]byte, 9))
	_ = binary.Write(&out, le, uint16(3))
	_ = binary.Write(&out, le, map[string]uint16{"arm64": 183, "amd64": 62}[goarch])
	_ = binary.Write(&out, le, uint32(1))
	_ = binary.Write(&out, le, [3]uint64{})
	_ = binary.Write(&out, le, uint32(0))
	for _, half := range []uint16{64, 56, 0, 64, 0, 0} {
		_ = binary.Write(&out, le, half)
	}
	return out.Bytes()
}
