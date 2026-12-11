package install

import (
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/home"
	"github.com/tmt-ninja/tmt/go/test/storagetest"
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

func suppliedPRSchema(schema nativePRApplicationSchema) func(string) (nativePRApplicationSchema, error) {
	return func(string) (nativePRApplicationSchema, error) { return schema, nil }
}

func TestVerifyNativePRManifestSchema(t *testing.T) {
	sourceSHA := strings.Repeat("1", 40)
	firstDigest, secondDigest := strings.Repeat("a", 64), strings.Repeat("b", 64)
	compiled := nativePRApplicationSchema{
		SchemaVersion: 1, Product: "cli", SourceSHA: sourceSHA,
		Databases: []nativePRDatabaseSchema{{Domain: "tmt-core-db", Version: 101}},
		SourceFiles: []nativePRSourceFile{
			{Path: "storage/001.sql", SHA256: firstDigest},
			{Path: "storage/migrations.go", SHA256: secondDigest},
		},
	}

	// Native compares typed records. The layout and member order of the
	// objects may differ from the compiled record, unlike array order.
	first := fmt.Sprintf(`{"sha256":%q,"path":"storage/001.sql"}`, firstDigest)
	second := fmt.Sprintf(`{"path":"storage/migrations.go","sha256":%q}`, secondDigest)
	raw := fmt.Sprintf(`{"source_files":[%s,%s],"databases":[{"version":101,"domain":"tmt-core-db"}],"source_sha":%q,"product":"cli","schema_version":1}`,
		first, second, sourceSHA)
	manifest := func(schema string) []byte {
		return []byte(`{"unrelated":true,"tmt_application_schema":` + schema + `}`)
	}

	for _, actions := range []*nativePRActionsEvidence{nil, {Candidate: nativePRCandidate{ApplicationSchema: compiled}}} {
		got, err := verifyNativePRManifestSchema(manifest(raw), suppliedPRSchema(compiled), actions)
		if err != nil || !got.equal(compiled) {
			t.Fatalf("matching closure = %+v, %v", got, err)
		}
	}

	const (
		unknown    = "Candidate, latest alpha and local application schemas must all be known."
		invalid    = "Invalid PR application-schema evidence."
		domain     = "Invalid or duplicate application-schema domain."
		path       = "Invalid or duplicate application-schema source path."
		closure    = "Candidate manifest schema does not match this compiled binary and source closure."
		provenance = "PR manifest application-schema evidence does not match its provenance."
	)
	for _, test := range []struct {
		name     string
		manifest []byte
		want     string
	}{
		{"missing field", []byte(`{}`), unknown},
		{"valid scalar has no schema", []byte(`true`), unknown},
		{"null version", manifest(strings.Replace(raw, `"version":101`, `"version":null`, 1)), unknown},
		{"unknown schema field", manifest(strings.Replace(raw, `"schema_version":1`, `"schema_version":1,"other":false`, 1)), unknown},
		{"duplicate manifest field", append(manifest(raw)[:len(manifest(raw))-1], []byte(`,"unrelated":false}`)...), errInvalidNativePRJSON.Error()},
		{"invalid JSON", []byte(`{} {}`), errInvalidNativePRJSON.Error()},
		{"uppercase source SHA", manifest(strings.Replace(raw, sourceSHA, strings.Repeat("A", 40), 1)), invalid},
		{"unknown domain", manifest(strings.Replace(raw, "tmt-core-db", "tmt-unknown-db", 1)), domain},
		{"version exceeds bound", manifest(strings.Replace(raw, "101", "2147483648", 1)), domain},
		{"extra valid domain", manifest(strings.Replace(raw, `"domain":"tmt-core-db"}`, `"domain":"tmt-core-db"},{"domain":"tmt-remote-db","version":1}`, 1)), closure},
		{"unsafe source path", manifest(strings.Replace(raw, "storage/001.sql", "storage/../001.sql", 1)), path},
		{"array order", manifest(strings.Replace(raw, first+","+second, second+","+first, 1)), path},
		{"changed digest", manifest(strings.Replace(raw, firstDigest, secondDigest, 1)), closure},
		{"changed database version", manifest(strings.Replace(raw, "101", "102", 1)), closure},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := verifyNativePRManifestSchema(test.manifest, suppliedPRSchema(compiled), &nativePRActionsEvidence{})
			if err == nil || err.Error() != test.want || !got.equal(nativePRApplicationSchema{}) {
				t.Fatalf("schema = %+v, %v, want zero and %q", got, err, test.want)
			}
		})
	}

	body := manifest(raw)
	atLimit := append(body, []byte(strings.Repeat(" ", (4<<20)-len(body)))...)
	if _, err := verifyNativePRManifestSchema(atLimit, suppliedPRSchema(compiled), nil); err != nil {
		t.Fatalf("manifest at size limit: %v", err)
	}
	if _, err := verifyNativePRManifestSchema(append(atLimit, ' '), suppliedPRSchema(compiled), nil); err != errInvalidNativePRJSON {
		t.Fatalf("oversized manifest: %v", err)
	}
	if _, err := verifyNativePRManifestSchema(manifest(raw), suppliedPRSchema(compiled), &nativePRActionsEvidence{}); err == nil || err.Error() != provenance {
		t.Fatalf("Actions mismatch after compiled match: %v", err)
	}
}

func TestVerifyNativePRLocalTransfer(t *testing.T) {
	transfer := testNativePRTransfer(t, 3)
	transfer = stageNativeHandoffFixture(t, t.TempDir(), transfer.ExpectedCurrent, release.NativeReleaseEvidence{
		Target: transfer.Target, Version: transfer.Version, ArchiveName: "private-cli.tar.gz", ReleaseID: testPRHandoffReleaseID,
		Channel: release.NativeAlpha,
	}, map[string][]byte{
		"tmt": []byte("private payload"), "LICENSE": []byte("license"),
		"NATIVE-INSTALL.md": []byte("guide"), "THIRD-PARTY-NOTICES.txt": []byte("notices"),
	})
	compiled, err := compiledNativePRSchema(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(transfer.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	var manifest map[string]json.RawMessage
	if err := json.Unmarshal(body, &manifest); err != nil {
		t.Fatal(err)
	}
	manifest["tmt_application_schema"], err = json.Marshal(compiled)
	if err != nil {
		t.Fatal(err)
	}
	body, err = json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(transfer.Manifest, body, 0600); err != nil {
		t.Fatal(err)
	}
	transfer.ManifestSHA256 = fmt.Sprintf("%x", sha256.Sum256(body))
	releaseWire := func(request nativeHandoffRequest) []byte {
		proof := fmt.Sprintf(`{"release_id":%d,"manifest_sha256":%q}`, request.ReleaseID, request.ManifestSHA256)
		return testNativePREvidenceWire(t, 4, request, "github-release", proof, false)
	}
	got, err := verifyNativePRLocalTransfer(releaseWire(transfer), 4, suppliedPRSchema(compiled))
	if err != nil || got.artifact.name != filepath.Base(transfer.Archive) ||
		got.artifact.version != transfer.Version || got.artifact.digest != transfer.ArchiveSHA256 ||
		string(got.artifact.files["tmt"]) != "private payload" || !got.artifact.executable["tmt"] ||
		!got.schema.equal(compiled) {
		t.Fatalf("published return transfer = %+v, %v", got, err)
	}

	var actions nativePRActionsEvidence
	if err := json.Unmarshal([]byte(testPRHandoffActions), &actions); err != nil {
		t.Fatal(err)
	}
	actions.Candidate.ApplicationSchema = compiled
	actions.Candidate.DistManifest.SHA256 = transfer.ManifestSHA256
	proof, err := json.Marshal(actions)
	if err != nil {
		t.Fatal(err)
	}
	pr := transfer
	pr.ReleaseID, pr.Channel = 0, "pr42"
	wire := testNativePREvidenceWire(t, 4, pr, "github-actions", string(proof), true)
	got, err = verifyNativePRLocalTransfer(wire, 4, suppliedPRSchema(compiled))
	if err != nil || got.evidence.Actions == nil || got.evidence.Transfer.ReleaseID != 0 ||
		got.evidence.Transfer.Channel != "pr42" || !got.schema.equal(compiled) {
		t.Fatalf("Actions transfer = %+v, %v", got, err)
	}

	linked := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(transfer.Archive, linked); err != nil {
		t.Fatal(err)
	}
	linkedManifest := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.Symlink(transfer.Manifest, linkedManifest); err != nil {
		t.Fatal(err)
	}
	oversized := filepath.Join(t.TempDir(), "manifest.json")
	if err := os.WriteFile(oversized, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(oversized, (4<<20)+1); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		change func(*nativeHandoffRequest)
		want   string
	}{
		{"manifest checksum before archive read", func(r *nativeHandoffRequest) { r.ManifestSHA256, r.Archive = "wrong", linked }, "Installer handoff manifest checksum mismatch."},
		{"archive symlink before schema", func(r *nativeHandoffRequest) { r.Archive = linked }, "Could not read a regular input file."},
		{"manifest symlink", func(r *nativeHandoffRequest) { r.Manifest = linkedManifest }, "Could not read a regular input file."},
		{"oversized manifest", func(r *nativeHandoffRequest) { r.Manifest = oversized }, "File exceeds the input bound."},
		{"version before schema", func(r *nativeHandoffRequest) { r.Version = "1.2.3-alpha.10" }, "Installer handoff release mismatch."},
		{"transfer archive digest before schema", func(r *nativeHandoffRequest) { r.ArchiveSHA256 = "wrong" }, "Installer handoff release mismatch."},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := transfer
			test.change(&request)
			got, err := verifyNativePRLocalTransfer(releaseWire(request), 4, suppliedPRSchema(nativePRApplicationSchema{}))
			if err == nil || err.Error() != test.want || got.artifact.files != nil {
				t.Fatalf("transfer = %+v, %v, want no payload and %q", got, err, test.want)
			}
		})
	}
	if _, err := os.Stat(filepath.Join(transfer.Prefix, "lib")); !os.IsNotExist(err) {
		t.Fatalf("local verification touched install namespace: %v", err)
	}

	t.Run("local schema observation", func(t *testing.T) {
		unmatched := compiled
		unmatched.Databases = []nativePRDatabaseSchema{{Domain: "tmt-core-db", Version: uint32(storage.SchemaVersion + 1)}}
		manifest["tmt_application_schema"], err = json.Marshal(unmatched)
		if err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal(manifest)
		if err != nil {
			t.Fatal(err)
		}
		request := transfer
		request.Manifest = filepath.Join(t.TempDir(), "manifest.json")
		request.ManifestSHA256 = fmt.Sprintf("%x", sha256.Sum256(body))
		if err := os.WriteFile(request.Manifest, body, 0600); err != nil {
			t.Fatal(err)
		}
		testNativePRLocalSchemaReadOnly(t, releaseWire(transfer), wire, releaseWire(request))
	})
}

func testNativePRLocalSchemaReadOnly(t *testing.T, published, actions, unmatched []byte) {
	t.Helper()
	world := t.TempDir()
	missingDir := filepath.Join(world, "missing")
	missing := home.Root{Dir: missingDir, Database: filepath.Join(missingDir, home.DatabaseName)}
	checkSnapshot := func(t *testing.T, root home.Root, wire []byte, refusal string, allowSHMReadMarks bool) {
		t.Helper()
		shmPath := root.Database + "-shm"
		var existingSHM os.FileInfo
		if allowSHMReadMarks {
			info, err := os.Lstat(shmPath)
			if err != nil || !info.Mode().IsRegular() {
				t.Fatalf("indexed WAL fixture requires an existing regular SHM: %v", err)
			}
			existingSHM = info
		}
		before := snapshotNativeInspection(t, world)
		got, err := observeNativePRLocalTransfer(t.Context(), root, wire, 4)
		after := snapshotNativeInspection(t, world)
		if existingSHM != nil {
			info, err := os.Lstat(shmPath)
			if err != nil || !os.SameFile(existingSHM, info) || info.Size() != existingSHM.Size() {
				t.Fatalf("observation replaced or resized the existing SHM: %v", err)
			}
			// SQLite's read-only connection can update read marks in
			// the existing index. Exempt its content only.
			index := after[shmPath]
			index.data = before[shmPath].data
			after[shmPath] = index
		}
		if !maps.Equal(before, after) {
			t.Fatalf("private namespace changed: before=%v after=%v", before, after)
		}
		if refusal != "" {
			if err == nil || err.Error() != refusal || got.artifact.files != nil {
				t.Fatalf("transfer = %+v, %v, want no payload and %q", got, err, refusal)
			}
			return
		}
		if err != nil || string(got.artifact.files["tmt"]) != "private payload" {
			t.Fatalf("transfer = %+v, %v", got, err)
		}
	}
	check := func(t *testing.T, root home.Root, wire []byte, refusal string) {
		t.Helper()
		checkSnapshot(t, root, wire, refusal, false)
	}
	t.Run("missing directory", func(t *testing.T) {
		check(t, missing, published, errUnknownNativePRSchema.Error())
	})
	t.Run("present empty directory", func(t *testing.T) {
		if err := os.Mkdir(missingDir, 0700); err != nil {
			t.Fatal(err)
		}
		check(t, missing, published, errUnknownNativePRSchema.Error())
	})
	t.Run("compiled mismatch before missing database", func(t *testing.T) {
		check(t, missing, unmatched, "Candidate manifest schema does not match this compiled binary and source closure.")
	})
	t.Run("Actions ignores missing database", func(t *testing.T) {
		check(t, missing, actions, "")
	})

	current := storagetest.Seed(t, filepath.Join(world, "current"))
	t.Run("same without sidecars", func(t *testing.T) {
		check(t, current, published, "")
	})
	dsn := url.URL{Scheme: "file", Path: current.Database, RawQuery: "mode=rw&_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)"}
	writer, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := writer.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := writer.ExecContext(t.Context(), "INSERT INTO _migrations VALUES (?, 'future', 'now')", storage.SchemaVersion+1); err != nil {
		t.Fatal(err)
	}
	const downgrade = "The selected application schema is older than local data; wait for a compatible release."
	t.Run("future indexed WAL refuses downgrade and permits existing SHM read marks", func(t *testing.T) {
		if _, err := os.Stat(current.Database + "-wal"); err != nil {
			t.Fatal(err)
		}
		checkSnapshot(t, current, published, downgrade, true)
	})
	t.Run("future unindexed WAL refuses downgrade without creating SHM", func(t *testing.T) {
		unindexedDir := filepath.Join(world, "unindexed")
		if err := os.Mkdir(unindexedDir, 0700); err != nil {
			t.Fatal(err)
		}
		unindexed := home.Root{Dir: unindexedDir, Database: filepath.Join(unindexedDir, home.DatabaseName)}
		for _, suffix := range []string{"", "-wal"} {
			body, err := os.ReadFile(current.Database + suffix)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(unindexed.Database+suffix, body, 0600); err != nil {
				t.Fatal(err)
			}
		}
		check(t, unindexed, published, downgrade)
	})
}

func testHistoricalActionsEvidence() (nativePRActionsEvidence, nativeHandoffRequest) {
	head := strings.Repeat("a", 40)
	digest := strings.Repeat("b", 64)
	const target = "x86_64-unknown-linux-musl"
	const version = "1.2.3-rc.1+fixture"
	const name = "tmt-cli-" + target + ".tar.gz"
	transfer := nativeHandoffRequest{
		Target: target, Version: version, Channel: "pr42", Archive: "/private/" + name, ArchiveSHA256: digest,
	}
	evidence := nativePRActionsEvidence{
		Repository: "tmt-ninja/tmt", RepositoryID: 5, PR: 42, HeadSHA: head,
		Producer: nativePRProducer{
			WorkflowID: 7, WorkflowPath: ".github/workflows/pr-rc.yml", WorkflowSHA256: digest,
			ToolingSHA: head, RunID: 9001, RunAttempt: 2,
		},
		Eligibility:       nativePREligibility{Label: "rc-build", LabelID: 9, EnabledEventID: 11, EnabledAtMS: 1000},
		CatalogArtifactID: 13, CatalogZipSHA256: digest, CatalogSHA256: digest,
		Candidate: nativePRCandidate{
			Product: "cli", Target: target, Version: version,
			ApplicationSchema: nativePRApplicationSchema{
				SchemaVersion: 1, Product: "cli", SourceSHA: head,
				Databases:   []nativePRDatabaseSchema{{Domain: "tmt-core-db", Version: 101}},
				SourceFiles: []nativePRSourceFile{{Path: "schema/001.sql", SHA256: digest}},
			},
			PayloadArtifact: nativePRPayloadArtifact{ID: 17, Name: "tmt-pr-rc-payload-v2-pr42-cli-" + target + "-9001-a2", ZipSHA256: digest, ZipBytes: 69 << 20},
			DistManifest:    nativePRArchiveMember{Name: "dist-manifest.json", SHA256: digest, Bytes: 4 << 20},
			Archive:         nativePRArchiveMember{Name: name, SHA256: digest, Bytes: 64 << 20},
			Verification:    nativePRVerification{PrepareRunID: 19, PrepareRunAttempt: 100, PrepareToolingSHA: head, SourceSHA: head, Complete: true},
		},
	}
	return evidence, transfer
}

func TestHistoricalNativePRActionsCandidate(t *testing.T) {
	const (
		identity = "Invalid installed PR identity."
		source   = "Invalid installed PR source identity."
		epoch    = "Invalid PR eligibility epoch."
		binding  = "Installed PR provenance does not match its release."
		invalid  = "Invalid, duplicate or incomplete PR candidate evidence."
		schema   = "Invalid PR application-schema evidence."
	)
	for _, test := range []struct {
		name   string
		change func(*nativePRActionsEvidence, *nativeHandoffRequest)
		want   string
	}{
		{name: "current repository and exact size ceilings"},
		{"previous repository", func(e *nativePRActionsEvidence, _ *nativeHandoffRequest) { e.Repository = "pj-tmt/tmt" }, ""},
		{"historical release-only repository", func(e *nativePRActionsEvidence, _ *nativeHandoffRequest) { e.Repository = "wkh237/tmt" }, binding},
		{"PR identity before other errors", func(e *nativePRActionsEvidence, _ *nativeHandoffRequest) {
			e.PR, e.HeadSHA, e.Eligibility.Label = 1<<31, "", ""
		}, identity},
		{"source identity before eligibility", func(e *nativePRActionsEvidence, _ *nativeHandoffRequest) {
			e.Producer.RunID, e.Eligibility.Label = 0, ""
		}, source},
		{"eligibility before release binding", func(e *nativePRActionsEvidence, r *nativeHandoffRequest) {
			e.Eligibility.EnabledAtMS, r.Target = 1001, ""
		}, epoch},
		{"safe integer ceiling", func(e *nativePRActionsEvidence, _ *nativeHandoffRequest) { e.RepositoryID = (1 << 53) - 1 }, ""},
		{"unsafe producer run", func(e *nativePRActionsEvidence, _ *nativeHandoffRequest) { e.Producer.RunID = 1 << 53 }, binding},
		{"channel bind", func(_ *nativePRActionsEvidence, r *nativeHandoffRequest) { r.Channel = "pr43" }, binding},
		{"archive bind precedes preparation", func(e *nativePRActionsEvidence, r *nativeHandoffRequest) {
			r.ArchiveSHA256, e.Candidate.Verification.Complete = "", false
		}, binding},
		{"non-native target", func(e *nativePRActionsEvidence, r *nativeHandoffRequest) {
			e.Candidate.Target, r.Target = "other", "other"
		}, invalid},
		{"malformed release version", func(e *nativePRActionsEvidence, r *nativeHandoffRequest) {
			e.Candidate.Version, r.Version = "1.2.3-01", "1.2.3-01"
		}, invalid},
		{"payload name binds producer attempt", func(e *nativePRActionsEvidence, _ *nativeHandoffRequest) { e.Producer.RunAttempt++ }, invalid},
		{"payload ZIP exceeds ceiling", func(e *nativePRActionsEvidence, _ *nativeHandoffRequest) { e.Candidate.PayloadArtifact.ZipBytes++ }, invalid},
		{"manifest exceeds ceiling", func(e *nativePRActionsEvidence, _ *nativeHandoffRequest) { e.Candidate.DistManifest.Bytes++ }, invalid},
		{"archive exceeds ceiling", func(e *nativePRActionsEvidence, _ *nativeHandoffRequest) { e.Candidate.Archive.Bytes++ }, invalid},
		{"preparation incomplete", func(e *nativePRActionsEvidence, _ *nativeHandoffRequest) { e.Candidate.Verification.Complete = false }, invalid},
		{"preparation head drift", func(e *nativePRActionsEvidence, _ *nativeHandoffRequest) {
			e.Candidate.Verification.SourceSHA = strings.Repeat("b", 40)
		}, invalid},
		{"schema head drift", func(e *nativePRActionsEvidence, _ *nativeHandoffRequest) {
			e.Candidate.ApplicationSchema.SourceSHA = strings.Repeat("b", 40)
		}, schema},
	} {
		t.Run(test.name, func(t *testing.T) {
			evidence, transfer := testHistoricalActionsEvidence()
			if test.change != nil {
				test.change(&evidence, &transfer)
			}
			err := evidence.validateCandidate(transfer)
			if test.want == "" && err != nil || test.want != "" && (err == nil || err.Error() != test.want) {
				t.Fatalf("historical candidate error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestHistoricalNativePRActionsAdmission(t *testing.T) {
	const (
		invalid   = "Invalid installed PR admission observation."
		schema    = "Invalid PR application-schema evidence."
		unknown   = "Candidate, latest alpha and local application schemas must all be known."
		ahead     = "The candidate schema is ahead of the latest alpha; explicit schema-ahead consent is required."
		downgrade = "The selected application schema is older than local data; wait for a compatible release."
	)
	for _, test := range []struct {
		name   string
		change func(*nativePRActionsEvidence)
		want   string
	}{
		{name: "old observation and exact three-day lifetime"},
		{"published after observation", func(e *nativePRActionsEvidence) { e.Admission.PublishedAtMS = 2001 }, invalid},
		{"published before eligibility", func(e *nativePRActionsEvidence) { e.Admission.PublishedAtMS = 999 }, invalid},
		{"expires at observation", func(e *nativePRActionsEvidence) { e.Admission.ExpiresAtMS = e.Admission.ObservedAtMS }, invalid},
		{"TTL exceeds three days", func(e *nativePRActionsEvidence) { e.Admission.ExpiresAtMS++ }, invalid},
		{"timestamp exceeds safe integer", func(e *nativePRActionsEvidence) { e.Admission.ObservedAtMS = 1 << 53 }, invalid},
		{"stale pull digest", func(e *nativePRActionsEvidence) { e.Admission.InitialPullSHA256 = "" }, invalid},
		{"malformed payload digest", func(e *nativePRActionsEvidence) { e.Admission.PayloadMetadataSHA256 = strings.Repeat("C", 64) }, invalid},
		{"missing alpha release", func(e *nativePRActionsEvidence) { e.Admission.LatestAlpha.ReleaseID = 0 }, invalid},
		{"numeric alpha prerelease", func(e *nativePRActionsEvidence) { e.Admission.LatestAlpha.Version = "1.2.3-alpha.9+fixture" }, ""},
		{"published stable is not alpha", func(e *nativePRActionsEvidence) { e.Admission.LatestAlpha.Version = "1.2.3" }, invalid},
		{"non-alpha prerelease", func(e *nativePRActionsEvidence) { e.Admission.LatestAlpha.Version = "1.2.3-alpha-preview" }, invalid},
		{"alpha schema before missing local", func(e *nativePRActionsEvidence) {
			e.Admission.LatestAlpha.ApplicationSchema.SourceSHA, e.Admission.LocalSchemas = "", nil
		}, schema},
		{"missing local despite consent", func(e *nativePRActionsEvidence) { e.Admission.LocalSchemas, e.Admission.SchemaAheadOptIn = nil, true }, unknown},
		{"captured schema ahead", func(e *nativePRActionsEvidence) { e.Admission.LatestAlpha.ApplicationSchema.Databases[0].Version-- }, ahead},
		{"captured schema ahead with consent", func(e *nativePRActionsEvidence) {
			e.Admission.LatestAlpha.ApplicationSchema.Databases[0].Version--
			e.Admission.SchemaAheadOptIn = true
		}, ""},
		{"downgrade takes precedence over missing consent", func(e *nativePRActionsEvidence) {
			e.Admission.LatestAlpha.ApplicationSchema.Databases[0].Version--
			e.Admission.LocalSchemas[0].Version++
		}, downgrade},
		{"consent cannot authorize downgrade", func(e *nativePRActionsEvidence) {
			e.Admission.LocalSchemas[0].Version++
			e.Admission.SchemaAheadOptIn = true
		}, downgrade},
		{"candidate before expired observation", func(e *nativePRActionsEvidence) {
			e.Candidate.Verification.Complete = false
			e.Admission.ExpiresAtMS = e.Admission.ObservedAtMS
		}, "Invalid, duplicate or incomplete PR candidate evidence."},
	} {
		t.Run(test.name, func(t *testing.T) {
			evidence, transfer := testHistoricalActionsEvidence()
			evidence.Admission = fixtureNativePRHistoricalAdmission(evidence)
			if test.change != nil {
				test.change(&evidence)
			}
			err := evidence.validateHistorical(transfer)
			if test.want == "" && err != nil || test.want != "" && (err == nil || err.Error() != test.want) {
				t.Fatalf("historical admission error = %v, want %q", err, test.want)
			}
		})
	}
}

func fixtureNativePRHistoricalAdmission(evidence nativePRActionsEvidence) nativePRAdmission {
	digest := strings.Repeat("b", 64)
	alpha := evidence.Candidate.ApplicationSchema
	alpha.SourceSHA = strings.Repeat("d", 40)
	alpha.Databases = []nativePRDatabaseSchema{{Domain: "tmt-core-db", Version: 101}}
	return nativePRAdmission{
		ObservedAtMS: 2000, PublishedAtMS: 1000, ExpiresAtMS: 1000 + 3*24*60*60*1000,
		PullSHA256: digest, TimelineSHA256: digest, InitialPullSHA256: digest, InitialTimelineSHA256: digest,
		CatalogInventorySHA256: digest, ProducerRunSHA256: digest, CatalogMetadataSHA256: digest, PayloadMetadataSHA256: digest,
		LatestAlpha: nativePRAlphaEvidence{
			ReleaseID: 23, Version: "1.2.3-alpha", ManifestSHA256: digest, ApplicationSchema: alpha,
		},
		LocalSchemas: []nativePRDatabaseSchema{{Domain: "tmt-core-db", Version: 101}},
	}
}

func TestNativePRSuccessorPlan(t *testing.T) {
	before := nativePRIdentity{number: 42, head: strings.Repeat("a", 40), run: 9001}
	newer := nativePRIdentity{number: 42, head: strings.Repeat("b", 40), run: 9002}
	stale := nativePRIdentity{number: 42, head: newer.head, run: before.run}
	other := nativePRIdentity{number: 43, head: newer.head, run: newer.run}
	current := release.NativeInstalledVersion{Version: "2.1.0-rc.1+fixture", Channel: "pr42"}
	for _, test := range []struct {
		name, candidate, pin, want string
		channel                    release.NativeChannel
		after                      *nativePRIdentity
		explicit, pinned           bool
	}{
		{"exact replay", current.Version, "preserve", "", "pr42", &before, false, false},
		{"newer run", "2.1.0-rc.2", "preserve", "", "pr42", &newer, false, false},
		{"rebased same run", "2.1.0-rc.2", "preserve", "The PR candidate must be newer than the installed run.", "pr42", &stale, false, false},
		{"build-only change", "2.1.0-rc.1+other", "preserve", "A different PR candidate at the same archived version requires an explicitly selected different channel.", "pr42", &newer, true, false},
		{"same run different version", "2.1.0-rc.2", "preserve", "Select a valid exact version or unpin, not both.", "pr42", &before, false, false},
		{"wrong receipt PR", "2.1.0-rc.2", "preserve", "PR channel policy requires matching PR, head and run evidence.", "pr42", &other, true, false},
		{"implicit cross PR", "2.1.0-rc.2", "preserve", "Explicitly select a different channel to switch a PR installation.", "pr43", &other, false, false},
		{"explicit cross PR", "2.1.0-rc.2", "preserve", "", "pr43", &other, true, false},
		{"published return", "1.0.0-alpha.9", "clear", "", release.NativeAlpha, nil, true, true},
		{"published return preserves pin", "1.0.0-alpha.9", "preserve", "The installation is pinned; explicitly select a version or unpin it.", release.NativeAlpha, nil, true, true},
		{"numeric downgrade", "2.0.0", "pin", "Native installation does not permit a version downgrade.", "pr42", &newer, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := current
			if test.pinned {
				state.PinnedVersion = state.Version
			}
			next, err := planNativePRVersion(&state, test.candidate, test.channel, test.pin, &before, test.after, test.explicit)
			if test.want != "" {
				if err == nil || err.Error() != test.want || next.Version != "" {
					t.Fatalf("plan = %+v, %v, want %q", next, err, test.want)
				}
			} else if err != nil || next.Version != test.candidate || next.Channel != test.channel || next.PinnedVersion != "" {
				t.Fatalf("plan = %+v, %v", next, err)
			}
		})
	}
}

func TestNativePRReceiptSourceBindsHistoricalEvidence(t *testing.T) {
	proof, transfer := testHistoricalActionsEvidence()
	proof.Admission = fixtureNativePRHistoricalAdmission(proof)
	wire, err := encodeNativePRReceiptSource(proof)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, source string
		channel      release.NativeChannel
		valid        bool
	}{
		{"current repository", string(wire), transfer.Channel, true},
		{"previous repository", strings.Replace(string(wire), `"repository":"tmt-ninja/tmt"`, `"repository":"pj-tmt/tmt"`, 1), transfer.Channel, true},
		{"wrong repository", strings.Replace(string(wire), `"repository":"tmt-ninja/tmt"`, `"repository":"other/tmt"`, 1), transfer.Channel, false},
		{"missing evidence", `{"kind":"github-actions","repository":"tmt-ninja/tmt"}`, transfer.Channel, false},
		{"extra field", `{"extra":true,` + string(wire[1:]), transfer.Channel, false},
		{"channel drift", string(wire), "pr43", false},
		{"published channel cannot adopt Actions", string(wire), release.NativeStable, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			receipt := nativeInstallReceipt{Channel: test.channel, Version: transfer.Version, Target: transfer.Target,
				Archive: filepath.Base(transfer.Archive), ArchiveSHA256: transfer.ArchiveSHA256, Source: []byte(test.source)}
			got, err := receipt.prEvidence()
			if test.valid {
				if err != nil || got == nil || *got.identity() != *proof.identity() {
					t.Fatalf("historical receipt refused: %v", err)
				}
			} else if err == nil || got != nil {
				t.Fatal("invalid receipt evidence accepted")
			}
		})
	}
}
