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
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

func TestNativeHandoffAdmitsOnlyTheStrictCurrentLayoutWire(t *testing.T) {
	// This row runs in this process, so clitest's hosted-only guard,
	// which reads a command's argv, never sees it. This is the same
	// refusal, stated here.
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("hosted-only rows (install, upgrade): they write provider or installation state, so they run only in GitHub Actions")
	}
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

func TestDecodePublishedNativeHandoffPinsLegacyProtocolAndBound(t *testing.T) {
	legacy := nativeHandoffRequest{
		Protocol: 1, Archive: "/private/archive.tar.gz", Manifest: "/private/manifest.json",
		Prefix: "/private/installation", Target: "aarch64-apple-darwin", Version: "1.2.3-alpha.4",
		ArchiveSHA256: strings.Repeat("a", 64), ManifestSHA256: strings.Repeat("b", 64),
		Channel: release.NativeAlpha, Pin: "preserve",
		ExpectedCurrent: "8faaf368-2d20-4720-aa0f-7731aa7dbf54", ReleaseID: 42,
	}
	body, err := json.Marshal(legacy)
	if err != nil {
		t.Fatal(err)
	}
	atLimit := append(bytes.Clone(body), bytes.Repeat([]byte(" "), NativeHandoffLimit-len(body))...)
	protocol := func(version string) []byte {
		return bytes.Replace(body, []byte(`"protocol":1`), []byte(`"protocol":`+version), 1)
	}
	for _, test := range []struct {
		name  string
		wire  []byte
		outer uint32
		want  bool
	}{
		{"legacy", body, 1, true},
		{"exact legacy limit", atLimit, 1, true},
		{"oversized legacy", append(bytes.Clone(atLimit), ' '), 1, false},
		{"current", protocol("3"), 3, true},
		{"legacy from current caller", body, 3, false},
		{"current from legacy caller", protocol("3"), 1, false},
		{"published PR legacy protocol", protocol("2"), 2, false},
		{"published PR current protocol", protocol("4"), 4, false},
		{"legacy request has duplicate protocol", append([]byte(`{"protocol":1,`), body[1:]...), 1, false},
		{"unknown field", append([]byte(`{"extra":true,`), body[1:]...), 1, false},
		{"missing target", bytes.Replace(body, []byte(`"target":"aarch64-apple-darwin",`), nil, 1), 1, false},
		{"null version", bytes.Replace(body, []byte(`"version":"1.2.3-alpha.4"`), []byte(`"version":null`), 1), 1, false},
		{"relative archive", bytes.Replace(body, []byte(`"/private/archive.tar.gz"`), []byte(`"archive.tar.gz"`), 1), 1, false},
		{"PR channel", bytes.Replace(body, []byte(`"channel":"alpha"`), []byte(`"channel":"pr1"`), 1), 1, false},
		{"invalid pin", bytes.Replace(body, []byte(`"pin":"preserve"`), []byte(`"pin":"keep"`), 1), 1, false},
		{"zero release", bytes.Replace(body, []byte(`"release_id":42`), []byte(`"release_id":0`), 1), 1, false},
		{"bad receipt UUID", bytes.Replace(body, []byte(legacy.ExpectedCurrent), []byte("bad"), 1), 1, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := decodePublishedNativeHandoff(test.wire, test.outer)
			if (err == nil) != test.want {
				t.Fatalf("protocol %d decoded %+v (%v), success want %t", test.outer, got, err, test.want)
			}
			if test.want {
				want := legacy
				want.Protocol = test.outer
				if got != want {
					t.Fatalf("request = %+v, want %+v", got, want)
				}
			}
		})
	}
}

func TestLegacyNativeHandoffLayoutSelectionPreservesPrivatePrefix(t *testing.T) {
	for _, test := range []struct {
		name       string
		wantFormer bool
		wantErr    bool
	}{
		{name: "missing prefix"},
		{name: "former only", wantFormer: true},
		{name: "empty replacement", wantFormer: true},
		{name: "active replacement"},
		{name: "dangling replacement pointer"},
		{name: "linked former namespace", wantErr: true},
		{name: "linked former releases", wantErr: true},
		{name: "former releases missing", wantErr: true},
		{name: "replacement parent inspection failure", wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			world := t.TempDir()
			prefix := filepath.Join(world, "prefix")
			lib := filepath.Join(prefix, "lib")
			former := filepath.Join(lib, "tmux-team")
			current := filepath.Join(lib, "tmt")
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			if test.name != "missing prefix" {
				must(os.MkdirAll(filepath.Join(prefix, "bin"), 0700))
				must(os.MkdirAll(lib, 0700))
				switch test.name {
				case "linked former namespace":
					linked := filepath.Join(world, "linked")
					must(os.MkdirAll(filepath.Join(linked, "releases"), 0700))
					must(os.Symlink(linked, former))
				case "linked former releases":
					must(os.Mkdir(former, 0700))
					must(os.Symlink(world, filepath.Join(former, "releases")))
				case "former releases missing":
					must(os.Mkdir(former, 0700))
				default:
					must(os.MkdirAll(filepath.Join(former, "releases"), 0700))
				}
			}
			switch test.name {
			case "empty replacement":
				must(os.Mkdir(current, 0700))
			case "active replacement":
				must(os.MkdirAll(filepath.Join(current, "releases", "active"), 0700))
				must(os.Symlink("releases/active", filepath.Join(current, "current")))
			case "dangling replacement pointer":
				must(os.Mkdir(current, 0700))
				must(os.Symlink("releases/missing", filepath.Join(current, "current")))
			case "replacement parent inspection failure":
				must(os.WriteFile(current, []byte("untouched"), 0600))
			}
			before := snapshotNativeInspection(t, world)
			got, err := legacyNativeHandoffRoot(prefix)
			want := ""
			if test.wantFormer {
				want = former
			}
			if got != want || (err != nil) != test.wantErr {
				t.Fatalf("former layout = %q (%v), want %q (error=%t)", got, err, want, test.wantErr)
			}
			if after := snapshotNativeInspection(t, world); !reflect.DeepEqual(before, after) {
				t.Fatal("layout selection changed the private prefix")
			}
		})
	}
}

func TestDecodeNativePRHandoffEnvelope(t *testing.T) {
	const (
		transfer = `{"protocol":1,"archive":"/private/cli.tar.gz","manifest":"/private/manifest.json","prefix":"/private/prefix","target":"x86_64-unknown-linux-gnu","version":"1.2.3-alpha.4","archive_sha256":"archive","manifest_sha256":"manifest","channel":"pr12","pin":"preserve","expected_current":"8faaf368-2d20-4720-aa0f-7731aa7dbf54","release_id":18446744073709551615}`
		evidence = `{"release_id":18446744073709551615}`
	)
	base := `{"protocol":2,"transfer":` + transfer + `,"provenance":{"kind":"github-release","evidence":` + evidence + `},"explicit_channel":false}`
	moved := strings.Replace(strings.Replace(base, `"protocol":2`, `"protocol":4`, 1), `"protocol":1`, `"protocol":3`, 1)
	actions := strings.Replace(strings.Replace(moved, "github-release", "github-actions", 1), `"explicit_channel":false`, `"explicit_channel":true`, 1)
	nested := func(levels int) string {
		payload := `{"nested":` + strings.Repeat("[", levels) + "0" + strings.Repeat("]", levels) + "}"
		return strings.Replace(base, evidence, payload, 1)
	}
	atLimit := base + strings.Repeat(" ", nativePRHandoffLimit-len(base))
	for _, test := range []struct {
		name, wire string
		outer      uint32
		inner      uint32
		kind       string
		explicit   bool
	}{
		{name: "legacy release with implicit channel", wire: base, outer: 2, inner: 1, kind: "github-release"},
		{name: "current Actions with explicit channel", wire: actions, outer: 4, inner: 3, kind: "github-actions", explicit: true},
		{name: "exact size limit", wire: atLimit, outer: 2, inner: 1, kind: "github-release"},
		{name: "root zero nesting limit", wire: nested(9), outer: 2, inner: 1, kind: "github-release"},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := decodeNativePRHandoffEnvelope([]byte(test.wire), test.outer)
			if err != nil || got.Protocol != test.outer || got.Transfer.Protocol != test.inner ||
				got.ProvenanceKind != test.kind || got.ExplicitChannel != test.explicit ||
				got.Transfer.ReleaseID != ^uint64(0) || got.Transfer.Channel != "pr12" {
				t.Fatalf("framing = %+v, %v", got, err)
			}
			if nested(9) != test.wire && string(got.Evidence) != evidence {
				t.Fatalf("raw evidence = %s, want %s", got.Evidence, evidence)
			}
		})
	}

	for _, test := range []struct {
		name, wire string
		outer      uint32
		want       string
	}{
		{name: "wrong outer for legacy wrapper", wire: base, outer: 4, want: "Unsupported PR installer handoff."},
		{name: "wrong outer for current wrapper", wire: moved, outer: 2, want: "Unsupported PR installer handoff."},
		{name: "current wrapper with legacy transfer", wire: strings.Replace(moved, `"protocol":3`, `"protocol":1`, 1), outer: 4, want: "Unsupported native installer handoff."},
		{name: "legacy wrapper with current transfer", wire: strings.Replace(base, `"protocol":1`, `"protocol":3`, 1), outer: 2, want: "Unsupported native installer handoff."},
		{name: "non-PR protocol", wire: base, outer: 1, want: "Unsupported native installer handoff."},
		{name: "exceeds size limit", wire: atLimit + " ", outer: 2, want: "Installer handoff exceeds its bound."},
		{name: "exceeds depth limit", wire: nested(10), outer: 2},
		{name: "trailing value", wire: base + "{}", outer: 2},
		{name: "invalid UTF-8", wire: strings.Replace(base, "private", "\xff", 1), outer: 2},
		{name: "duplicate escaped key", wire: strings.Replace(base, evidence, `{"a":1,"\u0061":2}`, 1), outer: 2},
		{name: "reserved key", wire: strings.Replace(base, evidence, `{"$serde_json::private::Number":"1"}`, 1), outer: 2},
		{name: "unknown envelope field", wire: `{"extra":0,` + base[1:], outer: 2},
		{name: "unknown provenance field", wire: strings.Replace(base, `{"kind":`, `{"extra":0,"kind":`, 1), outer: 2},
		{name: "unknown provenance kind", wire: strings.Replace(base, "github-release", "local-archive", 1), outer: 2},
		{name: "null provenance evidence", wire: strings.Replace(base, evidence, "null", 1), outer: 2},
		{name: "non-object provenance evidence", wire: strings.Replace(base, evidence, "[]", 1), outer: 2},
		{name: "missing explicit intent", wire: strings.Replace(base, `,"explicit_channel":false`, "", 1), outer: 2},
		{name: "null explicit intent", wire: strings.Replace(base, "false", "null", 1), outer: 2},
		{name: "non-boolean explicit intent", wire: strings.Replace(base, "false", `"false"`, 1), outer: 2},
		{name: "missing transfer field", wire: strings.Replace(base, `"pin":"preserve",`, "", 1), outer: 2},
		{name: "null transfer field", wire: strings.Replace(base, `"pin":"preserve"`, `"pin":null`, 1), outer: 2},
		{name: "unknown transfer field", wire: strings.Replace(base, `"pin":`, `"other":`, 1), outer: 2},
		{name: "uint64 overflow", wire: strings.Replace(base, "18446744073709551615", "18446744073709551616", 1), outer: 2},
	} {
		t.Run(test.name, func(t *testing.T) {
			want := test.want
			if want == "" {
				want = "Invalid or excessive PR metadata JSON."
			}
			got, err := decodeNativePRHandoffEnvelope([]byte(test.wire), test.outer)
			if err == nil || err.Error() != want || got.Protocol != 0 || got.Evidence != nil {
				t.Fatalf("framing = %+v, %v, want zero value and %q", got, err, want)
			}
		})
	}
}
