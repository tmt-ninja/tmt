package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
)

func TestFreshLocalExtensionInstallRequiresConsentBeforeAcquisition(t *testing.T) {
	if flavor.Trial {
		t.Skip("the trial has its own unconditional installation refusal test")
	}
	world := t.TempDir()
	environment := installProviderFixture(t, world)
	environment["TMT_GO_HOME"] = environment["TMT_HOME"]
	for key, value := range environment {
		t.Setenv(key, value)
	}
	prefix := filepath.Join(world, "new-prefix")
	manifest := filepath.Join(world, "manifest.json")
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	archiveRoot := "tmt-ops-" + target
	name := archiveRoot + ".tar.gz"
	archive := filepath.Join(world, name)
	args := []string{"extension", "install", "ops", "--archive", archive, "--manifest", manifest, "--prefix", prefix, "--json"}
	app := application{}
	var stdout, stderr bytes.Buffer
	if code := app.run(t.Context(), args, &stdout, &stderr); code != 1 || stderr.Len() != 0 ||
		!strings.Contains(stdout.String(), "EXTENSION_CONSENT_REQUIRED") {
		t.Fatalf("consent refusal = %d %s %s", code, &stdout, &stderr)
	}
	if _, err := os.Lstat(prefix); !os.IsNotExist(err) {
		t.Fatalf("refusal created prefix (%v)", err)
	}
	const version = "1.2.3"
	var payload bytes.Buffer
	gz := gzip.NewWriter(&payload)
	tarball := tar.NewWriter(gz)
	assets := []map[string]string{}
	for _, leaf := range []string{"tmt-ops", "LICENSE", "NATIVE-INSTALL.md", "THIRD-PARTY-NOTICES.txt"} {
		body, mode := []byte("private extension fixture"), int64(0644)
		if leaf == "tmt-ops" {
			body, mode = []byte("#!/bin/sh\nexit 49\n"), 0755
		}
		if err := tarball.WriteHeader(&tar.Header{Name: archiveRoot + "/" + leaf, Size: int64(len(body)), Mode: mode}); err != nil {
			t.Fatal(err)
		}
		if _, err := tarball.Write(body); err != nil {
			t.Fatal(err)
		}
		assets = append(assets, map[string]string{"path": leaf})
	}
	if err := tarball.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]any{
		"artifacts": map[string]any{name: map[string]any{
			"kind": "executable-zip", "name": name, "target_triples": []string{target},
			"checksums": map[string]string{"sha256": fmt.Sprintf("%x", sha256.Sum256(payload.Bytes()))}, "assets": assets,
		}},
		"releases": []map[string]any{{"app_name": "tmt-ops", "app_version": version, "artifacts": []string{name}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string][]byte{manifest: body, archive: payload.Bytes()} {
		if err := os.WriteFile(path, content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	stdout.Reset()
	stderr.Reset()
	if code := app.run(t.Context(), append(args, "--yes", "--channel=stable"), &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("fresh install = %d %s %s", code, &stdout, &stderr)
	}
	var report struct {
		Extension, Version, Executable string
		Installed, Changed             bool
	}
	expected, err := filepath.EvalSymlinks(prefix)
	if err != nil || json.Unmarshal(stdout.Bytes(), &report) != nil || report.Extension != "ops" ||
		report.Version != version || report.Executable != filepath.Join(expected, "bin", "tmt-ops") || !report.Installed || !report.Changed {
		t.Fatalf("install report = %s (%v)", &stdout, err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := app.run(t.Context(), append(args, "--yes"), &stdout, &stderr); code != 0 || stderr.Len() != 0 ||
		json.Unmarshal(stdout.Bytes(), &report) != nil || report.Changed || report.Version != version {
		t.Fatalf("replay should inherit stable and report unchanged: %d %s %s", code, &stdout, &stderr)
	}
	if _, err := os.Lstat(environment["TMT_HOME"]); !os.IsNotExist(err) {
		t.Fatalf("extension install opened Core storage (%v)", err)
	}
}
