package install

import (
	"bytes"
	"errors"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/flavor"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

func TestNativePRParentTransferFraming(t *testing.T) {
	proof, request := testHistoricalActionsEvidence()
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	proof.Candidate.Target = target
	proof.Candidate.Archive.Name = "tmt-cli-" + target + ".tar.gz"
	proof.Candidate.PayloadArtifact.Name = "tmt-pr-rc-payload-v2-pr42-cli-" + target + "-9001-a2"
	proof.Admission = fixtureNativePRHistoricalAdmission(proof)
	request.Target = target
	request.ExpectedCurrent = "12345678-1234-4234-8234-123456789abc"
	request.Pin = "preserve"
	request.Archive = "/fixture/<stage>/" + proof.Candidate.Archive.Name
	request.Manifest = "/fixture/<stage>/dist-manifest.json"
	request.Prefix = "/fixture/prefix"
	payload := nativePRPayload{archive: []byte("verified archive")}
	request.ArchiveSHA256 = nativePRDigest(payload.archive)
	proof.Candidate.Archive.SHA256 = request.ArchiveSHA256
	proof.Candidate.Archive.Bytes = uint64(len(payload.archive))
	payload.manifest = fixturePRAdmissionManifest(t, proof.Candidate, request.Version, proof.Candidate.ApplicationSchema)
	request.ManifestSHA256 = nativePRDigest(payload.manifest)
	proof.Candidate.DistManifest.SHA256 = request.ManifestSHA256
	proof.Candidate.DistManifest.Bytes = uint64(len(payload.manifest))
	actions := nativePRHandoffEvidence{Transfer: request, Actions: &proof, ExplicitChannel: true}
	wire, err := encodeNativePRParentTransfer(actions, payload)
	if err != nil || !bytes.HasPrefix(wire, []byte(`{"protocol":4,"transfer":{"protocol":3,"archive":"/fixture/<stage>/`)) ||
		!bytes.Contains(wire, []byte(`"release_id":0},"provenance":{"kind":"github-actions","evidence":{`)) ||
		!bytes.HasSuffix(wire, []byte(`,"explicit_channel":true}`)) {
		t.Fatalf("unexpected native Actions framing: %v", err)
	}
	decoded, err := decodeNativePRHandoffEvidence(wire, 4)
	if err != nil || decoded.Actions == nil || *decoded.Actions.identity() != *proof.identity() ||
		decoded.Transfer.ExpectedCurrent != request.ExpectedCurrent {
		t.Fatalf("Actions encoder did not round trip: %v", err)
	}
	published := nativePRHandoffEvidence{Transfer: request, Release: &nativePRReleaseEvidence{
		ReleaseID: 71, ManifestSHA256: request.ManifestSHA256,
	}}
	published.Transfer.Channel = release.NativeAlpha
	published.Transfer.ReleaseID = published.Release.ReleaseID
	wire, err = encodeNativePRParentTransfer(published, payload)
	if err != nil || !bytes.Contains(wire, []byte(`"release_id":71},"provenance":{"kind":"github-release","evidence":{`)) ||
		!bytes.HasSuffix(wire, []byte(`,"explicit_channel":false}`)) {
		t.Fatalf("unexpected native published-return framing: %v", err)
	}
	for _, test := range []struct {
		name, want string
		change     func(*nativePRHandoffEvidence, *nativePRPayload)
	}{
		{"archive drift", "Candidate does not match the verified release metadata.", func(_ *nativePRHandoffEvidence, p *nativePRPayload) { p.archive = []byte("other") }},
		{"missing bytes", "Candidate does not match the verified release metadata.", func(_ *nativePRHandoffEvidence, p *nativePRPayload) { p.manifest = nil }},
		{"invalid expected", "Invalid expected current release UUID.", func(e *nativePRHandoffEvidence, _ *nativePRPayload) { e.Transfer.ExpectedCurrent = "" }},
		{"unbound release ID", "Unsupported native installer handoff.", func(e *nativePRHandoffEvidence, _ *nativePRPayload) { e.Transfer.ReleaseID = 71 }},
		{"both provenances", "Unsupported native installer handoff.", func(e *nativePRHandoffEvidence, _ *nativePRPayload) { e.Release = published.Release }},
		{"over bound", "Installer handoff exceeds its bound.", func(e *nativePRHandoffEvidence, _ *nativePRPayload) {
			e.Transfer.Prefix = "/" + strings.Repeat("x", nativePRHandoffLimit)
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			e, p := actions, payload
			test.change(&e, &p)
			got, err := encodeNativePRParentTransfer(e, p)
			if err == nil || err.Error() != test.want || got != nil {
				t.Fatalf("frame = %v (len=%d), want %q", err, len(got), test.want)
			}
		})
	}
}

func TestNativePRParentReportFraming(t *testing.T) {
	current := NativeInstallation{receipt: nativeInstallReceipt{Prefix: "/fixture/prefix"}}
	current.root = current.activationRoot()
	current.executable = filepath.Join(current.root, "releases", "12345678-1234-4234-8234-123456789abc", flavor.Binary)
	next := release.NativeInstalledVersion{Version: "1.2.3-rc.1", Channel: "pr42"}
	active := filepath.Join(current.root, "releases", "12345678-1234-4234-8234-123456789abd", flavor.Binary)
	response := `{"protocol":4,"installation":{"executable":"` + current.Launcher() +
		`","active_executable":"` + active + `","version":"1.2.3-rc.1","changed":true},"error":null}`
	for _, test := range []struct {
		name, body                        string
		status                            int
		truncated, hasActivation, invalid bool
	}{
		{"success", response, 0, false, true, false},
		{"partial", strings.Replace(response, "null", `"durability failure"`, 1), 1, false, true, false},
		{"failure", `{"protocol":4,"installation":null,"error":"refused"}`, 1, false, false, false},
		{"wrong protocol", strings.Replace(response, `"protocol":4`, `"protocol":3`, 1), 0, false, false, true},
		{"duplicate key", strings.Replace(response, `"protocol":4`, `"protocol":4,"protocol":4`, 1), 0, false, false, true},
		{"wrong path", strings.Replace(response, active, "/fixture/unrelated", 1), 0, false, false, true},
		{"wrong status", response, 2, false, false, true},
		{"truncated", response, 0, true, false, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			result, err := decodeNativePRParentActivation(ports.Bounded{Stdout: []byte(test.body), ExitCode: test.status, Truncated: test.truncated}, current, next)
			if (result.ActiveExecutable == active) != test.hasActivation ||
				errors.Is(err, errNativeHandoffReport) != test.invalid ||
				(err != nil) != (test.invalid || test.status == 1) {
				t.Fatalf("report = %+v, %v", result, err)
			}
		})
	}
}
