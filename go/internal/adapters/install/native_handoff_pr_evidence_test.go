package install

import (
	"encoding/json"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
)

// Use native field names independently of the Go decoder. These bytes prove
// wire shape and transfer identity only. They are not acquisition evidence.
const testPRHandoffSchema = `{
	"schema_version":1,"product":"cli","source_sha":"a",
	"databases":[{"domain":"tmt-core-db","version":0}],
	"source_files":[{"path":"migrations.go","sha256":"b"}]
}`

const testPRHandoffActions = `{
	"repository":"tmt-ninja/tmt","repository_id":9007199254740993,"pr":42,"head_sha":"abc",
	"producer":{"workflow_id":1,"workflow_path":".github/workflows/pr-rc.yml","workflow_sha256":"workflow","tooling_sha":"tooling","run_id":18446744073709551615,"run_attempt":2},
	"eligibility":{"label":"rc-build","label_id":3,"enabled_event_id":4,"enabled_at_ms":5},
	"catalog_artifact_id":6,"catalog_zip_sha256":"catalog zip","catalog_sha256":"catalog",
	"candidate":{
		"product":"cli","target":"fixture","version":"1.2.3-alpha.4","application_schema":` + testPRHandoffSchema + `,
		"payload_artifact":{"id":7,"name":"payload","zip_sha256":"payload zip","zip_bytes":8},
		"dist_manifest":{"name":"manifest.json","sha256":"manifest","bytes":9},
		"archive":{"name":"cli.tar.gz","sha256":"archive","bytes":10},
		"verification":{"prepare_run_id":11,"prepare_run_attempt":12,"prepare_tooling_sha":"prepare tooling","source_sha":"source","complete":false}
	},
	"admission":{
		"observed_at_ms":13,"published_at_ms":14,"expires_at_ms":15,
		"pull_sha256":"pull","timeline_sha256":"timeline","initial_pull_sha256":"initial pull","initial_timeline_sha256":"initial timeline",
		"catalog_inventory_sha256":"catalog inventory","producer_run_sha256":"producer run","catalog_metadata_sha256":"catalog metadata","payload_metadata_sha256":"payload metadata",
		"latest_alpha":{"release_id":16,"version":"1.2.3-alpha.3","manifest_sha256":"alpha manifest","application_schema":` + testPRHandoffSchema + `},
		"local_schemas":[{"domain":"tmt-core-db","version":0}],"schema_ahead_opt_in":false
	}
}`

const testPRHandoffReleaseID = uint64(9007199254740995)
const testPRHandoffRelease = `{"manifest_sha256":"m\u0061nifest","release_id":9007199254740995}`

func testNativePRTransfer(t *testing.T, inner uint32) nativeHandoffRequest {
	t.Helper()
	target, ok := release.NativeTarget(runtime.GOOS, runtime.GOARCH)
	if !ok {
		t.Skip("native installer target unavailable")
	}
	return nativeHandoffRequest{
		Protocol: inner, Archive: "/private/cli.tar.gz", Manifest: "/private/manifest.json",
		Prefix: "/private/prefix", Target: target, Version: "1.2.3-alpha.4",
		ArchiveSHA256: "archive", ManifestSHA256: "manifest", Channel: "pr42", Pin: "preserve",
		ExpectedCurrent: "activation-validates-this", ReleaseID: 0,
	}
}

func testNativePREvidenceWire(t *testing.T, protocol uint32, transfer nativeHandoffRequest, kind, evidence string, explicit bool) []byte {
	t.Helper()
	body, err := json.Marshal(transfer)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Appendf(nil, `{"protocol":%d,"transfer":%s,"provenance":{"kind":%q,"evidence":%s},"explicit_channel":%t}`,
		protocol, body, kind, evidence, explicit)
}

func TestDecodeNativePRHandoffEvidence(t *testing.T) {
	for _, protocol := range []uint32{2, 4} {
		t.Run(fmt.Sprint(protocol), func(t *testing.T) {
			transfer := testNativePRTransfer(t, protocol-1)
			wire := testNativePREvidenceWire(t, protocol, transfer, "github-actions", testPRHandoffActions, false)
			got, err := decodeNativePRHandoffEvidence(wire, protocol)
			if err != nil || got.Protocol != protocol || got.Transfer != transfer || got.ExplicitChannel || got.Release != nil || got.Actions == nil {
				t.Fatalf("Actions handoff = %+v, %v", got, err)
			}
			actions := got.Actions
			if actions.RepositoryID != 9007199254740993 || actions.Producer.RunID != ^uint64(0) ||
				actions.Candidate.DistManifest.SHA256 != "manifest" || actions.Candidate.Verification.Complete ||
				actions.Admission.SchemaAheadOptIn || actions.Admission.LatestAlpha.ReleaseID != 16 ||
				len(actions.Admission.LocalSchemas) != 1 || actions.Admission.LocalSchemas[0].Version != 0 {
				t.Fatalf("Actions evidence lost data: %+v", actions)
			}

			transfer.ReleaseID = testPRHandoffReleaseID
			transfer.Channel = "ALpHA"
			wire = testNativePREvidenceWire(t, protocol, transfer, "github-release", testPRHandoffRelease, true)
			got, err = decodeNativePRHandoffEvidence(wire, protocol)
			transfer.Channel = release.NativeAlpha
			if err != nil || got.Protocol != protocol || got.Transfer != transfer || !got.ExplicitChannel ||
				got.Actions != nil || got.Release == nil || got.Release.ReleaseID != testPRHandoffReleaseID ||
				got.Release.ManifestSHA256 != "manifest" {
				t.Fatalf("published return handoff = %+v, %v", got, err)
			}
		})
	}
}

func TestDecodeNativePRHandoffEvidenceRequiresExactShape(t *testing.T) {
	transfer := testNativePRTransfer(t, 3)
	for _, test := range []struct {
		name    string
		before  string
		replace string
	}{
		{name: "nested missing false", before: `,"complete":false`},
		{name: "nested null false", before: `"complete":false`, replace: `"complete":null`},
		{name: "nested wrong boolean", before: `"schema_ahead_opt_in":false`, replace: `"schema_ahead_opt_in":"false"`},
		{name: "nested missing zero", before: `,"version":0`},
		{name: "nested null zero", before: `"version":0`, replace: `"version":null`},
		{name: "nested unknown", before: `{"name":"manifest.json"`, replace: `{"foreign":0,"name":"manifest.json"`},
		{name: "nested null array item", before: `{"path":"migrations.go","sha256":"b"}`, replace: "null"},
		{name: "nested null array", before: `[{"path":"migrations.go","sha256":"b"}]`, replace: "null"},
		{name: "nested wrong integer", before: `"prepare_run_attempt":12`, replace: `"prepare_run_attempt":12.0`},
	} {
		t.Run(test.name, func(t *testing.T) {
			data := strings.Replace(testPRHandoffActions, test.before, test.replace, 1)
			if data == testPRHandoffActions {
				t.Fatal("fixture mutation did not match")
			}
			wire := testNativePREvidenceWire(t, 2, transfer, "github-actions", data, false)
			// The outer protocol also differs. Native decodes all evidence
			// first, so the shape diagnostic takes precedence.
			if got, err := decodeNativePRHandoffEvidence(wire, 4); got != (nativePRHandoffEvidence{}) || err != errInvalidNativePRJSON {
				t.Fatalf("invalid shape = %+v, %v", got, err)
			}
		})
	}
	releaseTransfer := transfer
	releaseTransfer.ReleaseID = testPRHandoffReleaseID
	for _, data := range []string{`{"release_id":9007199254740995}`, `{"release_id":null,"manifest_sha256":"manifest"}`, `{"release_id":1,"manifest_sha256":"manifest","repository":"tmt"}`} {
		wire := testNativePREvidenceWire(t, 4, releaseTransfer, "github-release", data, false)
		if _, err := decodeNativePRHandoffEvidence(wire, 4); err != errInvalidNativePRJSON {
			t.Fatalf("Release shape %s returned %v", data, err)
		}
	}
}

func TestDecodeNativePRHandoffEvidenceRefusalOrder(t *testing.T) {
	base := testNativePRTransfer(t, 1)
	const unsupported = "Unsupported native installer handoff."
	for _, test := range []struct {
		name    string
		changes func(*nativeHandoffRequest)
		want    string
	}{
		{"digest before path", func(v *nativeHandoffRequest) { v.ManifestSHA256, v.Prefix = "wrong", "relative" }, unsupported},
		{"Actions release ID before path", func(v *nativeHandoffRequest) { v.ReleaseID, v.Prefix = 1, "relative" }, unsupported},
		{"path before target", func(v *nativeHandoffRequest) { v.Prefix, v.Target = "relative", "wrong" }, "Installer handoff paths must be absolute."},
		{"target before channel", func(v *nativeHandoffRequest) { v.Target, v.Channel = "wrong", "PR42" }, "Installer handoff target mismatch."},
		{"channel before pin", func(v *nativeHandoffRequest) { v.Channel, v.Pin = "pr042", "keep" }, "Invalid installer channel."},
		{"pin", func(v *nativeHandoffRequest) { v.Pin = "keep" }, "Invalid installer pin action."},
	} {
		t.Run(test.name, func(t *testing.T) {
			transfer := base
			test.changes(&transfer)
			wire := testNativePREvidenceWire(t, 2, transfer, "github-actions", testPRHandoffActions, false)
			if got, err := decodeNativePRHandoffEvidence(wire, 2); got != (nativePRHandoffEvidence{}) || err == nil || err.Error() != test.want {
				t.Fatalf("refusal = %+v, %v, want %q", got, err, test.want)
			}
		})
	}

	transfer := base
	transfer.ReleaseID, transfer.Archive = testPRHandoffReleaseID, "relative"
	for _, evidence := range []string{
		`{"release_id":0,"manifest_sha256":"manifest"}`,
		`{"release_id":1,"manifest_sha256":"manifest"}`,
		`{"release_id":9007199254740995,"manifest_sha256":"wrong"}`,
	} {
		wire := testNativePREvidenceWire(t, 2, transfer, "github-release", evidence, true)
		if _, err := decodeNativePRHandoffEvidence(wire, 2); err == nil || err.Error() != unsupported {
			t.Fatalf("Release cross-check %s returned %v", evidence, err)
		}
	}
}

func TestParseNativePRHandoffChannel(t *testing.T) {
	for input, want := range map[string]release.NativeChannel{
		"stable": release.NativeStable, "StAbLe": release.NativeStable, "ALPHA": release.NativeAlpha,
		"pr1": "pr1", "pr2147483647": "pr2147483647",
		"ſtable": "", " alpha": "", "PR1": "", "pr": "", "pr0": "", "pr01": "", "pr+1": "", "pr2147483648": "",
	} {
		got, ok := parseNativePRHandoffChannel(input)
		if ok != (want != "") || ok && got != want {
			t.Errorf("channel %q = %q, %t, want %q", input, got, ok, want)
		}
	}
}
