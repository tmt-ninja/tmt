package install

import (
	"bytes"
	"context"
	"errors"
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

func TestNativePRParentProcessFences(t *testing.T) {
	current := NativeInstallation{receipt: nativeInstallReceipt{Prefix: "/fixture/prefix"}}
	current.root = current.activationRoot()
	current.executable = filepath.Join(current.root, "releases", "12345678-1234-4234-8234-123456789abc", flavor.Binary)
	next := release.NativeInstalledVersion{Version: "1.2.3-rc.1", Channel: "pr42"}
	active := filepath.Join(current.root, "releases", "12345678-1234-4234-8234-123456789abd", flavor.Binary)
	stage := "/fixture/stage"
	input := []byte("verified frame")
	stale := errors.New("fixture changed before activation")
	for _, test := range []struct {
		name, probe, want                            string
		cancels, cancelDuringConfirm, stale, partial bool
	}{
		// Native names the mismatching field (handoff.rs describe_json_mismatch;
		// handoff/tests.rs :227-230 holds the same form for protocol 3).
		{name: "probe drift", probe: `{"protocol":3}`, want: ErrNativeHandoffUnsupported.Error() + ` (probe: JSON mismatch: field "protocol": expected 4, got 3)`},
		{name: "duplicate probe field", probe: `{"protocol":4,"protocol":4}`, want: ErrNativeHandoffUnsupported.Error()},
		{name: "cancel before transfer", probe: `{"protocol":4}`, cancels: true, want: context.Canceled.Error()},
		{name: "cancel during recheck", probe: `{"protocol":4}`, cancelDuringConfirm: true, want: context.Canceled.Error()},
		{name: "receipt drift", probe: `{"protocol":4}`, stale: true, want: stale.Error()},
		{name: "partial activation", probe: `{"protocol":4}`, partial: true, want: "fixture durability failure"},
		{name: "success", probe: `{"protocol":4}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			calls := 0
			confirmed := false
			var events []string
			runner := fixtureHandoffPublisher(func(child context.Context, spec ports.ProcessSpec) (ports.Bounded, error) {
				calls++
				if spec.Path != filepath.Join(stage, "candidate", "tmt") || spec.MaxOut != nativePRHandoffLimit ||
					!slices.Equal(spec.Env, []string{"PATH=/private/bin"}) {
					t.Fatal("child received an unexpected path, bound or environment")
				}
				if calls == 1 {
					if spec.Timeout != 30*time.Second || len(spec.Stdin) != 0 ||
						!slices.Equal(spec.Args, []string{"__native-install", "--handoff-version", "4", "--probe", "--json"}) {
						t.Fatal("wrong protocol probe")
					}
					if test.cancels {
						cancel()
					}
					return ports.Bounded{Stdout: []byte(test.probe)}, nil
				}
				if calls != 2 || !confirmed || spec.Timeout != 60*time.Second || !bytes.Equal(spec.Stdin, input) ||
					!slices.Equal(spec.Args, []string{"__native-install", "--handoff-version", "4", "--json"}) {
					t.Fatal("transfer failed to retain the exact staged child and frame")
				}
				cancel()
				if child.Err() != nil {
					t.Fatal("parent cancellation interrupted the activated child's ownership")
				}
				report := `{"protocol":4,"installation":{"executable":"` + current.Launcher() +
					`","active_executable":"` + active + `","version":"1.2.3-rc.1","changed":true},"error":null}`
				if test.partial {
					return ports.Bounded{Stdout: []byte(strings.Replace(report, "null", `"fixture durability failure"`, 1)), ExitCode: 1}, nil
				}
				return ports.Bounded{Stdout: []byte(report)}, nil
			})
			env := nativeHandoffEnv([]string{"PATH=/private/bin", "GH_TOKEN=fake-primary", "GITHUB_TOKEN=fake-secondary"})
			got, err := runNativeHandoffProcess(ctx, runner, env, stage, current, next, nativeMovedPRHandoffVersion, nativePRHandoffLimit,
				func() ([]byte, error) { return input, nil }, func() error {
					confirmed = true
					if test.cancelDuringConfirm {
						cancel()
					}
					if test.stale {
						return stale
					}
					return nil
				}, func(event release.NativeProgress) { events = append(events, event.Kind) })
			completed := test.want == "" || test.partial
			if completed {
				if calls != 2 || got.ActiveExecutable != active || got.State != next ||
					!slices.Equal(events, []string{"activating", "activated"}) {
					t.Fatalf("unsettled verified report = %+v, %v", got, err)
				}
			} else if calls != 1 || got.ActiveExecutable != "" {
				t.Fatal("refused probe or receipt reached transfer")
			}
			if test.want == "" && err != nil || test.want != "" && (err == nil || err.Error() != test.want) {
				t.Fatalf("parent error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestNativePRParentRefusesNonGoBeforeRunner(t *testing.T) {
	if !flavor.NativeCompatible || flavor.Trial {
		t.Skip("merged parent only")
	}
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Fatal("unsupported fixture target")
	}
	name := "tmt-cli-" + target + ".tar.gz"
	request := stageNativeHandoffFixture(t, "/fixture/absent", "", release.NativeReleaseEvidence{
		Target: target, Version: "1.2.3", ArchiveName: name, Channel: "pr42",
	}, map[string][]byte{"tmt": []byte("fixture non-Go executable"), "LICENSE": []byte("fixture"),
		"NATIVE-INSTALL.md": []byte("fixture"), "THIRD-PARTY-NOTICES.txt": []byte("fixture")})
	manifest, err := os.ReadFile(request.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := os.ReadFile(request.Archive)
	if err != nil {
		t.Fatal(err)
	}
	runner := fixtureHandoffPublisher(func(context.Context, ports.ProcessSpec) (ports.Bounded, error) {
		t.Fatal("non-Go archive reached child execution")
		return ports.Bounded{}, nil
	})
	current := NativeInstallation{receipt: nativeInstallReceipt{Target: target}}
	result, err := activateNativePRHandoffParent(t.Context(), runner, nil, current,
		nativePRHandoffEvidence{Transfer: request}, nativePRPayload{manifest: manifest, archive: archive}, nil)
	if err == nil || err.Error() != "Native archive does not contain the TMT Go executable. Nothing was changed." || result.ActiveExecutable != "" {
		t.Fatalf("wrong preflight refusal: %+v, %v", result, err)
	}
}
