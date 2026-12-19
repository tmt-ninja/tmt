//go:build darwin || linux

package install

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

// Tests of install behavior stand in for the signature gate: the archives they
// build are unsigned. The gate itself is tested in the release package with
// throwaway keys, and the tests below pin that every local archive path calls
// it with the exact inputs and stops on its refusal (#8127).
func init() {
	VerifyLocalRelease = func(string, string, string, string, []byte, []byte) error { return nil }
}

func TestLocalCLIArchiveStopsOnTheGateRefusal(t *testing.T) {
	target, supported := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !supported {
		t.Skip("native release target unavailable")
	}
	const root, version = "gate-candidate", "1.2.3-alpha.4"
	const name = root + ".tar.gz"
	entries := []extensionArchiveTestEntry{
		{name: "tmt", body: "fixture bytes, never executed", mode: 0755},
		{name: "LICENSE", body: "fixture license", mode: 0644},
		{name: "NATIVE-INSTALL.md", body: "fixture guidance", mode: 0644},
		{name: "THIRD-PARTY-NOTICES.txt", body: "fixture notices", mode: 0644},
	}
	assets := []map[string]string{}
	for _, entry := range entries {
		assets = append(assets, map[string]string{"path": entry.name})
	}
	compressed := writeExtensionArchiveFixture(t, root, entries)
	manifestBody, err := json.Marshal(map[string]any{
		"releases": []map[string]any{{"app_name": "tmt-cli", "app_version": version, "artifacts": []string{name}}},
		"artifacts": map[string]any{name: map[string]any{
			"kind": "executable-zip", "name": name, "target_triples": []string{target},
			"checksums": map[string]string{"sha256": fmt.Sprintf("%x", sha256.Sum256(compressed))}, "assets": assets,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	world := t.TempDir()
	archive, manifest := filepath.Join(world, name), filepath.Join(world, "dist-manifest.json")
	for path, body := range map[string][]byte{archive: compressed, manifest: manifestBody} {
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	saved := VerifyLocalRelease
	defer func() { VerifyLocalRelease = saved }()
	refusal := errors.New("gate refused")
	var calls []string
	VerifyLocalRelease = func(product, got, gotTarget, path string, manifestBytes, body []byte) error {
		calls = append(calls, fmt.Sprintf("%s %s %s %s manifest=%d archive=%d", product, got, gotTarget, filepath.Base(path), len(manifestBytes), len(body)))
		return refusal
	}
	if _, err := verifyLocalCLIArchive(manifest, archive, target); !errors.Is(err, refusal) {
		t.Fatalf("CLI archive passed the gate refusal: %v", err)
	}
	want := fmt.Sprintf("cli %s %s %s manifest=%d archive=%d", version, target, name, len(manifestBody), len(compressed))
	if len(calls) != 1 || calls[0] != want {
		t.Fatalf("gate calls %q, want %q", calls, want)
	}
	gateInstallCheck(t, archive, manifest, target, refusal)
}

func TestLocalExtensionArchiveStopsOnTheGateRefusal(t *testing.T) {
	target, supported := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !supported {
		t.Skip("native release target unavailable")
	}
	const version = "0.1.0-alpha.4"
	name := "tmt-ops-" + target + ".tar.gz"
	// Not a valid archive: the gate must refuse before anything decodes it.
	body := []byte("not an archive")
	manifestBody, err := json.Marshal(map[string]any{
		"releases": []map[string]any{{"app_name": "tmt-ops", "app_version": version, "artifacts": []string{name}}},
		"artifacts": map[string]any{name: map[string]any{
			"kind": "executable-zip", "name": name, "target_triples": []string{target},
			"checksums": map[string]string{"sha256": fmt.Sprintf("%x", sha256.Sum256(body))},
			"assets":    []map[string]string{{"path": "tmt-ops"}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	world := t.TempDir()
	archive, manifest := filepath.Join(world, name), filepath.Join(world, "dist-manifest.json")
	for path, content := range map[string][]byte{archive: body, manifest: manifestBody} {
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	saved := VerifyLocalRelease
	defer func() { VerifyLocalRelease = saved }()
	refusal := errors.New("gate refused")
	var product string
	VerifyLocalRelease = func(got, _, _, _ string, _, _ []byte) error { product = got; return refusal }
	if _, err := verifyLocalExtensionArchive("ops", manifest, archive, target); !errors.Is(err, refusal) || product != "ops" {
		t.Fatalf("extension archive passed the gate refusal (product %q): %v", product, err)
	}
}
