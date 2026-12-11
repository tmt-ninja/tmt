package install

import (
	"archive/tar"
	"crypto/sha256"
	"encoding/json"
	"fmt"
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
	"github.com/tmt-ninja/tmt/go/test/nativegolden"
)

func TestOfflineCLIArchiveAdmissionMatchesNative(t *testing.T) {
	target, supported := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !supported {
		t.Skip("native release target unavailable")
	}
	const root = "private-offline-candidate"
	const name = root + ".tar.gz"
	const version = "1.2.3-alpha.4"
	healthy := []extensionArchiveTestEntry{
		{name: "tmt", body: "fixture bytes, never executed", mode: 0755},
		{name: "LICENSE", body: "fixture license", mode: 0644},
		{name: "NATIVE-INSTALL.md", body: "fixture guidance", mode: 0644},
		{name: "THIRD-PARTY-NOTICES.txt", body: "fixture notices", mode: 0644},
		{name: "tmt-driver-herdr", body: "fixture companion", mode: 0755},
	}
	for _, tc := range []struct {
		name, refusal string
	}{
		{name: "valid archive with companion"},
		{name: "valid archive without companion"},
		{name: "wrong target", refusal: "Native archive metadata or target does not match."},
		{name: "wrong digest", refusal: "Native archive checksum mismatch."},
		{name: "duplicate owner", refusal: "Native archive must belong to exactly one TMT release."},
		{name: "undeclared companion", refusal: "Unexpected native archive path."},
		{name: "unsafe tar entry", refusal: "Native archive requires nonempty regular files with safe permissions."},
		{name: "linked archive", refusal: "Could not read a regular input file."},
		{name: "linked manifest", refusal: "Could not read a regular input file."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			world := t.TempDir()
			entries := slices.Clone(healthy)
			switch tc.name {
			case "valid archive without companion":
				entries = entries[:len(entries)-1]
			case "unsafe tar entry":
				entries[0].kind, entries[0].body = tar.TypeSymlink, ""
			}
			assets := make([]map[string]string, 0, len(entries))
			for _, entry := range entries {
				if tc.name == "undeclared companion" && entry.name == "tmt-driver-herdr" {
					continue
				}
				assets = append(assets, map[string]string{"path": entry.name})
			}
			compressed := writeExtensionArchiveFixture(t, root, entries)
			digest := fmt.Sprintf("%x", sha256.Sum256(compressed))
			manifestTarget := target
			if tc.name == "wrong target" {
				manifestTarget = target + "-other"
			}
			if tc.name == "wrong digest" {
				digest = strings.Repeat("0", 64)
			}
			releases := []map[string]any{{"app_name": "tmt-cli", "app_version": version, "artifacts": []string{name}}}
			if tc.name == "duplicate owner" {
				releases = append(releases, releases[0])
			}
			manifestBody, err := json.Marshal(map[string]any{
				"releases": releases,
				"artifacts": map[string]any{name: map[string]any{
					"kind": "executable-zip", "name": name, "target_triples": []string{manifestTarget},
					"checksums": map[string]string{"sha256": digest}, "assets": assets,
				}},
			})
			if err != nil {
				t.Fatal(err)
			}
			archive := filepath.Join(world, name)
			manifest := filepath.Join(world, "dist-manifest.json")
			for _, input := range []struct {
				path string
				body []byte
				link bool
			}{
				{archive, compressed, tc.name == "linked archive"},
				{manifest, manifestBody, tc.name == "linked manifest"},
			} {
				leaf := input.path
				if input.link {
					leaf += ".payload"
					if err := os.Symlink(leaf, input.path); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.WriteFile(leaf, input.body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			got, err := verifyLocalCLIArchive(manifest, archive, target)
			wantNative := "admitted"
			if tc.refusal != "" {
				wantNative = "refused: " + tc.refusal
				if err == nil || err.Error() != tc.refusal || got.files != nil {
					t.Fatalf("archive verification = %+v (%v), want %q", got, err, tc.refusal)
				}
			} else {
				if err != nil || got.name != name || got.version != version || got.target != target ||
					got.digest != digest || len(got.files) != len(entries) {
					t.Fatalf("archive verification = %+v (%v)", got, err)
				}
				for _, entry := range entries {
					if string(got.files[entry.name]) != entry.body {
						t.Errorf("%s bytes differ", entry.name)
					}
				}
			}
			t.Run("native", func(t *testing.T) {
				if !flavor.NativeCompatible {
					t.Skip("native's recorded side is the nativecompat build's")
				}
				// Native's side is recorded (nativegolden): the peer links
				// native_install::install with a stop checkpoint.
				peer := nativegolden.Peer(t, "TMT_GO_OFFLINE_CLI_ORACLE")
				got := nativegolden.Bytes(t, "admission", []string{world, "<world>"}, func() []byte {
					result, err := clitest.RunSpec(t.Context(), ports.ProcessSpec{
						Path: peer, Dir: world, Timeout: 8 * time.Second, MaxOut: 4096,
						Args: []string{archive, manifest, filepath.Join(world, "never-created"), target},
						Env: []string{"HOME=" + filepath.Join(world, "home"), "TMT_HOME=" + filepath.Join(world, "core"),
							"TMT_GO_HOME=" + filepath.Join(world, "go")},
					})
					if err != nil || result.ExitCode != 0 || result.Truncated {
						t.Fatalf("native archive admission: exit=%d stdout=%q stderr=%q err=%v", result.ExitCode, result.Stdout, result.Stderr, err)
					}
					return result.Stdout
				})
				if string(got) != wantNative+"\n" {
					t.Fatalf("native archive admission = %q, want %q", got, wantNative)
				}
			})
		})
	}
}
