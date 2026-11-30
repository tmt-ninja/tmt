package install

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

func TestNativeHandoffAdmitsOnlyTheStrictCurrentLayoutWire(t *testing.T) {
	request := nativeHandoffRequest{
		Protocol: NativeHandoffVersion, Archive: "/private/archive.tar.gz", Manifest: "/private/manifest.json",
		Prefix: "/private/installation", Target: "aarch64-apple-darwin", Version: "1.2.3-alpha.4",
		ArchiveSHA256: strings.Repeat("a", 64), ManifestSHA256: strings.Repeat("b", 64),
		Channel: release.NativeAlpha, Pin: "preserve",
		ExpectedCurrent: "8faaf368-2d20-4720-aa0f-7731aa7dbf54", ReleaseID: 42,
	}
	valid, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	if parsed, err := decodeNativeHandoff(valid); err != nil || parsed != request {
		t.Fatalf("handoff request = %+v, %v", parsed, err)
	}
	for _, tc := range []struct {
		name string
		body []byte
	}{
		{"legacy namespace protocol", bytes.Replace(valid, []byte(`"protocol":3`), []byte(`"protocol":1`), 1)},
		{"unknown field", append([]byte(`{"extra":true,`), valid[1:]...)},
		{"duplicate protocol", append([]byte(`{"protocol":3,`), valid[1:]...)},
		{"relative prefix", bytes.Replace(valid, []byte(`"/private/installation"`), []byte(`"relative"`), 1)},
		{"invalid pin", bytes.Replace(valid, []byte(`"preserve"`), []byte(`"unset"`), 1)},
		{"invalid receipt", bytes.Replace(valid, []byte(request.ExpectedCurrent), []byte("wrong"), 1)},
		{"oversized", append(bytes.Repeat([]byte(" "), NativeHandoffLimit), valid...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if installation, err := InstallNativeHandoff(t.Context(), tc.body); err == nil || installation != nil {
				t.Fatalf("invalid handoff = %+v, %v", installation, err)
			}
		})
	}
}

func TestNativeHandoffReusesTheInstalledPinPolicy(t *testing.T) {
	current := release.NativeInstalledVersion{
		Version: "1.2.3-alpha.4", Channel: release.NativeAlpha, PinnedVersion: "1.2.3-alpha.4",
	}
	request := nativeHandoffRequest{Version: "1.2.3-alpha.5", Channel: release.NativeAlpha, Pin: "preserve"}
	if _, err := request.selection(current); err == nil {
		t.Fatal("a preserved older pin admitted a different candidate")
	}
	retained := request
	retained.Version = current.Version
	selection, err := retained.selection(current)
	if err != nil || selection.SkippedPinned || selection.Exact != current.Version {
		t.Fatalf("preserved pin skipped the transferred archive check: %+v, %v", selection, err)
	}
	for _, pin := range []string{"clear", "pin"} {
		request.Pin = pin
		selection, err := request.selection(current)
		if err != nil {
			t.Fatal(err)
		}
		next, err := selection.Plan(current, request.Version)
		want := ""
		if pin == "pin" {
			want = request.Version
		}
		if err != nil || next.PinnedVersion != want || next.Version != request.Version {
			t.Fatalf("%s planned %+v, %v", pin, next, err)
		}
	}
}

func stageNativeHandoffFixture(t *testing.T, prefix, current string, evidence release.NativeReleaseEvidence, files map[string][]byte) nativeHandoffRequest {
	t.Helper()
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	var compressed bytes.Buffer
	gzipWriter := gzip.NewWriter(&compressed)
	tarWriter := tar.NewWriter(gzipWriter)
	root := strings.TrimSuffix(evidence.ArchiveName, ".tar.gz")
	assets := make([]map[string]string, 0, len(names))
	for _, name := range names {
		mode := int64(0644)
		if name == "tmt" {
			mode = 0755
		}
		if err := tarWriter.WriteHeader(&tar.Header{Name: root + "/" + name, Mode: mode, Size: int64(len(files[name])), Typeflag: tar.TypeReg}); err != nil {
			t.Fatal(err)
		}
		if _, err := tarWriter.Write(files[name]); err != nil {
			t.Fatal(err)
		}
		assets = append(assets, map[string]string{"path": name})
	}
	if err := tarWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	archiveDigest := fmt.Sprintf("%x", sha256.Sum256(compressed.Bytes()))
	manifest, err := json.Marshal(map[string]any{
		"artifacts": map[string]any{evidence.ArchiveName: map[string]any{
			"assets": assets, "name": evidence.ArchiveName, "kind": "executable-zip", "target_triples": []string{evidence.Target},
			"checksums": map[string]string{"sha256": archiveDigest},
		}},
		"releases": []map[string]any{{
			"app_name": "tmt-cli", "app_version": evidence.Version, "artifacts": []string{evidence.ArchiveName},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	archivePath, manifestPath := filepath.Join(dir, evidence.ArchiveName), filepath.Join(dir, "dist-manifest.json")
	for path, body := range map[string][]byte{archivePath: compressed.Bytes(), manifestPath: manifest} {
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return nativeHandoffRequest{
		Protocol: NativeHandoffVersion, Archive: archivePath, Manifest: manifestPath, Prefix: prefix, Target: evidence.Target,
		Version: evidence.Version, ArchiveSHA256: archiveDigest, ManifestSHA256: fmt.Sprintf("%x", sha256.Sum256(manifest)),
		Channel: evidence.Channel, Pin: "preserve", ExpectedCurrent: current, ReleaseID: evidence.ReleaseID,
	}
}

func proveNativeHandoffChild(t *testing.T, staged, privateOracle string, selected NativeInstallation, request nativeHandoffRequest) {
	t.Helper()
	const command = "__native-install"
	const expectedProbe = "{\"protocol\":3}\n"
	executables := []string{staged}
	if os.Getenv("TMT_GO_PARITY_NATIVE") != "" {
		executables = append(executables, privateOracle)
	}
	for _, executable := range executables {
		probe := runNativeManagedFixture(t, executable, command, "--handoff-version", "3", "--probe", "--json")
		if string(probe.Stdout) != expectedProbe {
			t.Fatalf("protocol probe = %s", probe.Stdout)
		}
	}
	run := func(want int) *NativeHandoffInstallation {
		t.Helper()
		body, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		result := invokeNativeManagedFixtureInput(t, staged, "", body, command, "--handoff-version", "3", "--json")
		var document struct {
			Protocol     int
			Installation *NativeHandoffInstallation
			Error        *string
		}
		if err := json.Unmarshal(result.Stdout, &document); err != nil || len(result.Stderr) != 0 ||
			result.ExitCode != want || document.Protocol != NativeHandoffVersion ||
			(document.Error == nil) != (want == 0) || (document.Installation != nil) != (want == 0) {
			t.Fatalf("handoff = %s %q (exit %d, decode %v)", result.Stdout, result.Stderr, result.ExitCode, err)
		}
		return document.Installation
	}
	// The first request still names the superseded receipt.
	run(1)
	if err := confirmNativeCurrent(selected); err != nil {
		t.Fatalf("stale handoff changed the current receipt: %v", err)
	}
	request.ExpectedCurrent, request.Pin = selected.releaseID, "pin"
	installation := run(0)
	after, err := ReadNativeInstallation(selected.Launcher())
	if err != nil || !installation.Changed || installation.Executable != selected.Launcher() ||
		installation.ActiveExecutable != after.Executable() || installation.Version != request.Version ||
		after.releaseID == selected.releaseID || after.State().PinnedVersion != request.Version {
		t.Fatalf("handoff activation = %+v, installed %+v, %v", installation, after.State(), err)
	}
	request.ExpectedCurrent = after.releaseID
	replay := run(0)
	if replay.Changed || replay.ActiveExecutable != installation.ActiveExecutable || confirmNativeCurrent(after) != nil {
		t.Fatalf("handoff replay changed receipt = %+v", replay)
	}
}
