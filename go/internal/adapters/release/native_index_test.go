package release

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestMain(m *testing.M) {
	// A test that accidentally selects production acquisition fails before
	// it can construct an HTTP transport. Fixtures inject their own get.
	newNativeHTTPSClient = func() *http.Client {
		panic("default native release transport constructed in a test")
	}
	os.Exit(clitest.RunGuarded(m, false))
}

type nativeLoopbackTransport struct {
	server *url.URL
	tls    http.RoundTripper
}

func (t nativeLoopbackTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	local := request.Clone(request.Context())
	local.URL.Scheme, local.URL.Host = t.server.Scheme, t.server.Host
	local.Host = t.server.Host
	return t.tls.RoundTrip(local)
}

func nativeLoopbackGet(t *testing.T, handler http.Handler) nativeReleaseGet {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	server.StartTLS()
	t.Cleanup(server.Close)
	sink, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	client := server.Client()
	client.Transport = nativeLoopbackTransport{server: sink, tls: client.Transport}
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return nativeHTTPSGet(client)
}

func TestNativeUpgradeMetadataChecksPointerRecordAndManifestWithoutArchive(t *testing.T) {
	const version = "2.1.3-alpha.4"
	const target = "aarch64-apple-darwin"
	const tag = "v" + version
	const archiveName = "tmt-cli-" + target + ".tar.gz"
	hash := func(body []byte) string { return fmt.Sprintf("%x", sha256.Sum256(body)) }
	payload := []byte("fixture archive bytes")
	candidateChecksum := hash(payload)
	sourceSHA := strings.Repeat("f", 40)
	manifest := []byte(fmt.Sprintf(`{"artifacts":{"%[1]s":{"kind":"executable-zip","name":"%[1]s","target_triples":["%[2]s"],"checksums":{"sha256":"%[3]s"}}},"releases":[{"app_name":"tmt-cli","app_version":"%[4]s","artifacts":["%[1]s"]}],"tmt_application_schema":{"schema_version":1,"product":"cli","source_sha":"%[5]s","databases":[{"domain":"tmt-core-db","version":101}],"source_files":[{"path":"storage/schema.sql","sha256":"%[6]s"}]}}`,
		archiveName, target, candidateChecksum, version, sourceSHA, hash([]byte("private schema fixture"))))
	identity := nativeIdentity{SchemaVersion: 1, Product: "cli", Tag: tag, Version: version}
	asset := func(repo, name string, body []byte) nativeAsset {
		return nativeAsset{Name: name, URL: nativeReleaseURL(repo, tag+"/"+name), Size: len(body), SHA256: hash(body)}
	}
	record := nativeRecord{
		nativeIdentity: identity, ReleaseID: 123, SourceSHA: sourceSHA,
		Manifest: asset(previousNativeRepository, nativeManifestName, manifest),
		Archives: make(map[string]nativeAsset),
	}
	for _, triple := range nativeTargets {
		record.Archives[triple] = asset(previousNativeRepository, "tmt-cli-"+triple+".tar.gz", payload)
	}
	marshal := func(value any) []byte {
		t.Helper()
		raw, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	recordBytes := marshal(record)
	pointer := nativePointer{
		nativeIdentity: identity, Channel: NativeAlpha, Sequence: 1,
		Record: nativeAsset{
			URL:    nativeIndexURL(previousNativeRepository, "records/"+tag+".json"),
			Size:   len(recordBytes),
			SHA256: hash(recordBytes),
		},
	}
	path := func(raw string) string {
		t.Helper()
		value, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		return value.Path
	}
	pointerPath := path(nativeIndexURL(repository, "channels/cli/alpha.json"))
	recordPath := path(nativeIndexURL(repository, "records/"+tag+".json"))
	exactPath := path(nativeReleaseURL(repository, tag+"/"+nativeRecordName))
	manifestPath := path(nativeReleaseURL(repository, tag+"/"+nativeManifestName))
	for _, scenario := range []struct {
		name         string
		exact        string
		adjust       func(map[string][]byte)
		wantError    string
		wantRequests []string
	}{
		{name: "latest rewrites previous repository", wantRequests: []string{pointerPath, pointerPath + ".sig", recordPath, manifestPath}},
		{name: "exact skips pointer", exact: version, wantRequests: []string{exactPath, exactPath + ".sig", manifestPath}},
		{name: "record tampering stops before manifest", adjust: func(routes map[string][]byte) {
			routes[recordPath] = []byte(strings.Replace(string(recordBytes), strings.Repeat("f", 40), strings.Repeat("e", 40), 1))
		}, wantError: "size and SHA-256", wantRequests: []string{pointerPath, pointerPath + ".sig", recordPath}},
		{name: "manifest tampering stops before archive", adjust: func(routes map[string][]byte) {
			routes[manifestPath] = []byte(strings.Replace(string(manifest), candidateChecksum, strings.Repeat("0", 64), 1))
		}, wantError: "size and SHA-256", wantRequests: []string{pointerPath, pointerPath + ".sig", recordPath, manifestPath}},
		{name: "pointer cannot select a new origin", adjust: func(routes map[string][]byte) {
			bad := pointer
			bad.Record.URL = "https://example.invalid/" + tag + ".json"
			routes[pointerPath] = marshal(bad)
		}, wantError: "record URL mismatch", wantRequests: []string{pointerPath, pointerPath + ".sig"}},
		{name: "absent pointer has native diagnostic", adjust: func(routes map[string][]byte) {
			delete(routes, pointerPath)
		}, wantError: "No published cli release in the alpha channel yet. Nothing was changed.", wantRequests: []string{pointerPath}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			routes := map[string][]byte{
				pointerPath: marshal(pointer), recordPath: recordBytes, exactPath: recordBytes, manifestPath: manifest,
			}
			if scenario.adjust != nil {
				scenario.adjust(routes)
			}
			var mu sync.Mutex
			var gotPaths []string
			keys, sign := signedIndexFixture(t)
			routes[pointerPath+".sig"] = sign(indexPointer, routes[pointerPath])
			routes[exactPath+".sig"] = sign(indexRecord, routes[exactPath])
			source := &NativeSource{keys: keys, get: nativeLoopbackGet(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				gotPaths = append(gotPaths, r.URL.Path)
				mu.Unlock()
				if r.UserAgent() != "tmt" {
					t.Errorf("native requester User-Agent = %q", r.UserAgent())
				}
				body, ok := routes[r.URL.Path]
				if !ok {
					http.NotFound(w, r)
					return
				}
				_, _ = w.Write(body)
			}))}
			got, err := source.Metadata(t.Context(), NativeAlpha, scenario.exact, target)
			if scenario.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), scenario.wantError) {
					t.Fatalf("metadata refusal = %+v (%v), want %q", got, err, scenario.wantError)
				}
			} else {
				fingerprint := hash(marshal([]any{record.ReleaseID, hash(manifest), candidateChecksum}))
				if err != nil || got.Channel != NativeAlpha || got.Version != version ||
					got.ArchiveName != archiveName || got.ArchiveBytes != uint64(len(payload)) || got.Fingerprint != fingerprint ||
					got.archive.URL != nativeReleaseURL(repository, tag+"/"+archiveName) {
					t.Fatalf("metadata = %+v (%v)", got, err)
				}
				if version, ok := got.CoreSchemaVersion(); !ok || version != 101 {
					t.Fatalf("authenticated Core schema = %d, %t", version, ok)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if !reflect.DeepEqual(gotPaths, scenario.wantRequests) {
				t.Fatalf("unexpected acquisition, including any archive request: %v, want %v", gotPaths, scenario.wantRequests)
			}
		})
	}
}

func TestNativeUpgradePreviewSchemaRejectsUnprovedManifestEvidence(t *testing.T) {
	sourceSHA := strings.Repeat("a", 40)
	base := fmt.Sprintf(`{"tmt_application_schema":{"schema_version":1,"product":"cli","source_sha":"%s","databases":[{"domain":"tmt-core-db","version":101}],"source_files":[{"path":"storage/schema.sql","sha256":"%s"}]}}`, sourceSHA, strings.Repeat("b", 64))
	for _, tc := range []struct{ name, old, replacement string }{
		{"source mismatch", sourceSHA, strings.Repeat("c", 40)},
		{"unknown field", `"schema_version":1`, `"schema_version":1,"extra":true`},
		{"missing version", `,"version":101`, ""},
		{"extra local domain", `"version":101}`, `"version":101},{"domain":"tmt-remote-db","version":1}`},
		{"parent traversal", "storage/schema.sql", "storage/../schema.sql"},
		{"malformed digest", strings.Repeat("b", 64), "bad"},
		{"duplicate key", `"version":101`, `"version":101,"version":102`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifest := strings.Replace(base, tc.old, tc.replacement, 1)
			if got := nativeManifestCoreSchema([]byte(manifest), sourceSHA); got != nil {
				t.Fatalf("unproved schema accepted: %d", *got)
			}
		})
	}
}

func TestNativeReleaseHTTPRefusesUnapprovedRedirectAndOversizedBody(t *testing.T) {
	get := nativeLoopbackGet(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/relative":
			w.Header().Set("Location", "/target")
			w.WriteHeader(http.StatusFound)
		case "/api":
			w.Header().Set("Location", "https://api.github.com/target")
			w.WriteHeader(http.StatusFound)
		case "/redirect":
			w.Header().Set("Location", "https://release-assets.githubusercontent.com/target")
			w.WriteHeader(http.StatusFound)
		case "/target":
			_, _ = w.Write([]byte("123456"))
		}
	}))
	for _, scenario := range []struct {
		path, problem string
		limit         int
	}{
		{"/relative", "redirect location is not approved", 6},
		{"/api", "release download cannot redirect to api.github.com", 6},
		{"/target", "release response exceeds its byte bound", 5},
		{"/redirect", "", 6},
	} {
		body, err := get(context.Background(), "https://github.com"+scenario.path, "application/octet-stream", scenario.limit, nil)
		if scenario.problem != "" && (err == nil || !strings.Contains(err.Error(), scenario.problem)) {
			t.Fatalf("%s = %q (%v), want %q", scenario.path, body, err, scenario.problem)
		}
		if scenario.problem == "" && (err != nil || string(body) != "123456") {
			t.Fatalf("%s = %q (%v)", scenario.path, body, err)
		}
	}
}

func TestLatestExtensionVersionUsesOnlyFixtureMetadata(t *testing.T) {
	const product = "ops"
	const version = "1.2.3"
	const tag = "tmt-ops-v" + version
	pointerURL := nativeIndexURL(repository, "channels/ops/stable.json")
	recordURL := nativeIndexURL(repository, "records/"+tag+".json")
	identity := nativeIdentity{SchemaVersion: 1, Product: product, Tag: tag, Version: version}
	marshal := func(value any) []byte {
		t.Helper()
		body, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	asset := func(name string) nativeAsset {
		return nativeAsset{Name: name, URL: nativeReleaseURL(repository, tag+"/"+name), Size: 1, SHA256: strings.Repeat("a", 64)}
	}
	record := nativeRecord{
		nativeIdentity: identity, ReleaseID: 19, SourceSHA: strings.Repeat("b", 40),
		Manifest: asset(nativeManifestName), Archives: make(map[string]nativeAsset),
	}
	for _, target := range nativeTargets {
		record.Archives[target] = asset("tmt-ops-" + target + ".tar.gz")
	}
	for _, state := range []string{"valid", "wrong product", "changed bytes", "wrong archive", "missing pointer", "missing record", "missing signature"} {
		t.Run(state, func(t *testing.T) {
			recordBytes := marshal(record)
			if state == "wrong archive" {
				recordBytes = []byte(strings.Replace(string(recordBytes), "tmt-ops-aarch64-apple-darwin.tar.gz", "tmt-cli-aarch64-apple-darwin.tar.gz", 1))
			}
			pointer := nativePointer{nativeIdentity: identity, Channel: NativeStable, Sequence: 1,
				Record: nativeAsset{
					URL:  nativeIndexURL(previousNativeRepository, "records/"+tag+".json"),
					Size: len(recordBytes), SHA256: fmt.Sprintf("%x", sha256.Sum256(recordBytes)),
				}}
			if state == "wrong product" {
				pointer.Product = "remote"
			}
			if state == "changed bytes" {
				recordBytes = []byte(strings.Replace(string(recordBytes), strings.Repeat("b", 40), strings.Repeat("c", 40), 1))
			}
			var calls []string
			keys, sign := signedIndexFixture(t)
			source := &NativeSource{keys: keys, get: func(ctx context.Context, address, accept string, limit int, observe nativeDownloadObserver) ([]byte, error) {
				calls = append(calls, address)
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 10*time.Second || observe != nil {
					t.Fatal("release observation escaped the metadata deadline or enabled downloads")
				}
				switch address {
				case pointerURL:
					if limit != nativePointerLimit || accept != "application/json" {
						t.Fatal("incorrect pointer request")
					}
					if state == "missing pointer" {
						return nil, errNativeReleaseNotFound
					}
					return marshal(pointer), nil
				case pointerURL + ".sig":
					if state == "missing signature" {
						return nil, errNativeReleaseNotFound
					}
					return sign(indexPointer, marshal(pointer)), nil
				case recordURL:
					if state == "missing record" {
						return nil, errNativeReleaseNotFound
					}
					if limit != len(recordBytes) || accept != "application/octet-stream" {
						t.Fatal("record read did not use the declared bound")
					}
					return recordBytes, nil
				default:
					t.Fatalf("unexpected access to %s", address)
					return nil, nil
				}
			}}
			got, err := source.LatestExtensionVersion(t.Context(), product, NativeStable)
			if state == "valid" && (err != nil || got != version) || state != "valid" && (err == nil || got != "") {
				t.Fatalf("version=%q error=%v", got, err)
			}
			if errors.Is(err, ErrNativePointerMissing) != (state == "missing pointer") {
				t.Fatalf("wrong pointer classification %v", err)
			}
			want := []string{pointerURL, pointerURL + ".sig", recordURL}
			switch state {
			case "wrong product", "missing signature":
				want = want[:2]
			case "missing pointer":
				want = want[:1]
			}
			if !reflect.DeepEqual(calls, want) {
				t.Fatalf("requests=%q, want %q", calls, want)
			}
		})
	}
}

func TestAcquireExtensionUsesOnlyFixtureTransport(t *testing.T) {
	const product = "page"
	const target = "aarch64-apple-darwin"
	const name = "tmt-page-" + target + ".tar.gz"
	for _, tc := range []struct {
		name          string
		channel       NativeChannel
		exact, defect string
		wantRequests  int
		wantEvents    string
		skip          bool
	}{
		{name: "latest alpha", channel: NativeAlpha, wantRequests: 5, wantEvents: "selected download downloaded verifying verified"},
		{name: "lagging pointer skips strict verification", channel: NativeAlpha, defect: "manifest checksum", skip: true, wantRequests: 5, wantEvents: "selected download downloaded"},
		{name: "lagging decision requires intact download", channel: NativeAlpha, defect: "archive changed", skip: true, wantRequests: 5, wantEvents: "selected download"},
		{name: "exact stable", channel: NativeStable, exact: "1.2.3", wantRequests: 4, wantEvents: "selected download downloaded verifying verified"},
		{name: "missing pointer", channel: NativeAlpha, defect: "pointer not found", wantRequests: 1},
		{name: "missing exact", channel: NativeStable, exact: "1.2.3", defect: "record not found", wantRequests: 1},
		{name: "wrong exact channel", channel: NativeStable, exact: "1.2.3-alpha.4"},
		{name: "record size and digest", channel: NativeAlpha, defect: "record changed", wantRequests: 3},
		{name: "three supported targets required", channel: NativeAlpha, defect: "missing target", wantRequests: 3},
		// Native release_tests.rs (#7275): an index from before the Intel Mac
		// drop is read and its Intel archive never chosen; a malformed retired
		// entry or an unknown target still refuses.
		{name: "older index with Intel Mac", channel: NativeAlpha, defect: "retired target", wantRequests: 5, wantEvents: "selected download downloaded verifying verified"},
		{name: "retired target malformed", channel: NativeAlpha, defect: "retired target malformed", wantRequests: 3},
		{name: "unknown target", channel: NativeAlpha, defect: "unknown target", wantRequests: 3},
		{name: "manifest bytes", channel: NativeAlpha, defect: "manifest changed", wantRequests: 4, wantEvents: "selected"},
		{name: "manifest identity", channel: NativeAlpha, defect: "manifest version", wantRequests: 4, wantEvents: "selected"},
		{name: "manifest ambiguity", channel: NativeAlpha, defect: "manifest ambiguous", wantRequests: 4, wantEvents: "selected"},
		{name: "archive bytes", channel: NativeAlpha, defect: "archive changed", wantRequests: 5, wantEvents: "selected download"},
		{name: "archive checksum differs from manifest", channel: NativeAlpha, defect: "manifest checksum", wantRequests: 5, wantEvents: "selected download downloaded verifying"},
		{name: "invalid inventory", channel: NativeAlpha, defect: "inventory", wantRequests: 5, wantEvents: "selected download downloaded verifying"},
		{name: "PR channel", channel: NativeChannel("pr19")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			version := "1.2.3-alpha.4"
			if tc.channel == NativeStable {
				version = "1.2.3"
			}
			tag := nativeProductTag(product, version)
			pointerURL := nativeIndexURL(repository, "channels/"+product+"/"+string(tc.channel)+".json")
			exactURL := nativeReleaseURL(repository, tag+"/"+nativeRecordName)
			recordURL := nativeIndexURL(repository, "records/"+tag+".json")
			marshal := func(value any) []byte {
				t.Helper()
				body, err := json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
				return body
			}
			digest := func(body []byte) string { return fmt.Sprintf("%x", sha256.Sum256(body)) }
			asset := func(name string, body []byte) nativeAsset {
				return nativeAsset{Name: name, URL: nativeReleaseURL(repository, tag+"/"+name), Size: len(body), SHA256: digest(body)}
			}
			compressed := []byte("private archive bytes")
			checksum := digest(compressed)
			if tc.defect == "manifest checksum" {
				checksum = strings.Repeat("0", 64)
			}
			publishedVersion := version
			if tc.defect == "manifest version" {
				publishedVersion = "2.0.0"
			}
			manifestEntry := map[string]any{"kind": "executable-zip", "name": name, "target_triples": []string{target},
				"checksums": map[string]string{"sha256": checksum}}
			artifacts := map[string]any{name: manifestEntry}
			archiveNames := []string{name}
			if tc.defect == "manifest ambiguous" {
				artifacts["alternate.tar.gz"] = manifestEntry
				archiveNames = append(archiveNames, "alternate.tar.gz")
			}
			manifest := marshal(map[string]any{"artifacts": artifacts,
				"releases": []map[string]any{{"app_name": "tmt-page", "app_version": publishedVersion, "artifacts": archiveNames}}})
			identity := nativeIdentity{SchemaVersion: 1, Product: product, Tag: tag, Version: version}
			record := nativeRecord{nativeIdentity: identity, ReleaseID: 19, SourceSHA: strings.Repeat("a", 40),
				Manifest: asset(nativeManifestName, manifest), Archives: make(map[string]nativeAsset)}
			for _, nativeTarget := range nativeTargets {
				record.Archives[nativeTarget] = asset("tmt-page-"+nativeTarget+".tar.gz", compressed)
			}
			switch tc.defect {
			case "missing target":
				delete(record.Archives, nativeTargets[1])
			case "retired target":
				record.Archives[RetiredTarget] = asset("tmt-page-"+RetiredTarget+".tar.gz", compressed)
			case "retired target malformed":
				record.Archives[RetiredTarget] = asset("other.tar.gz", compressed)
			case "unknown target":
				record.Archives["riscv64gc-unknown-linux-musl"] = asset("tmt-page-riscv64gc-unknown-linux-musl.tar.gz", compressed)
			}
			recordBody := marshal(record)
			pointer := marshal(nativePointer{nativeIdentity: identity, Channel: tc.channel, Sequence: 1,
				Record: nativeAsset{URL: nativeIndexURL(previousNativeRepository, "records/"+tag+".json"), Size: len(recordBody), SHA256: digest(recordBody)}})
			archive := record.Archives[target]
			type read struct {
				url, accept string
				limit       int
				body        []byte
			}
			keys, sign := signedIndexFixture(t)
			want := []read{{pointerURL, "application/json", nativePointerLimit, pointer},
				{pointerURL + ".sig", "application/json", indexSignatureLimit, sign(indexPointer, pointer)},
				{recordURL, "application/octet-stream", len(recordBody), recordBody},
				{record.Manifest.URL, "application/octet-stream", len(manifest), manifest},
				{archive.URL, "application/octet-stream", len(compressed), compressed}}
			if tc.exact != "" {
				want = append([]read{{exactURL, "application/json", nativeRecordLimit, recordBody},
					{exactURL + ".sig", "application/json", indexSignatureLimit, sign(indexRecord, recordBody)}}, want[3:]...)
			}
			want = want[:tc.wantRequests]
			calls := 0
			var events []string
			var deadline time.Time
			source := &NativeSource{keys: keys, get: func(ctx context.Context, address, accept string, limit int, observe nativeDownloadObserver) ([]byte, error) {
				if calls >= len(want) {
					t.Fatalf("unexpected read %s", address)
				}
				expected := want[calls]
				calls++
				end, ok := ctx.Deadline()
				if !ok || time.Until(end) > 60*time.Second || !deadline.IsZero() && end != deadline ||
					address != expected.url || accept != expected.accept || limit != expected.limit ||
					(observe != nil) != (address == archive.URL) {
					t.Fatalf("unexpected request: %s %s %d, deadline=%v", address, accept, limit, end)
				}
				deadline = end
				if observe != nil {
					observe(uint64(len(compressed)), nil)
				}
				switch {
				case (tc.defect == "pointer not found" && address == pointerURL) ||
					(tc.defect == "record not found" && address == exactURL):
					return nil, errNativeReleaseNotFound
				case (tc.defect == "record changed" && address == recordURL) ||
					(tc.defect == "manifest changed" && address == record.Manifest.URL) ||
					(tc.defect == "archive changed" && address == archive.URL):
					body := bytes.Clone(expected.body)
					body[0] ^= 1
					return body, nil
				}
				return expected.body, nil
			}}
			verified, considered := false, false
			evidence, err := source.AcquireExtension(t.Context(), product, tc.channel, tc.exact, target, func(progress NativeProgress) {
				events = append(events, progress.Kind)
				if progress.Kind == "selected" && (progress.Version != version || progress.ArchiveBytes != uint64(len(compressed))) {
					t.Fatalf("selected event = %+v", progress)
				}
			}, ExtensionArchiveChecks{
				SkipVerification: func(candidate NativeReleaseEvidence) (bool, error) {
					considered = true
					if events[len(events)-1] != "downloaded" || candidate.Version != version {
						t.Fatalf("early or mismatched decision: %+v %v", candidate, events)
					}
					return tc.skip, nil
				},
				Verify: func(candidate NativeReleaseEvidence, metadata, payload []byte) error {
					if !bytes.Equal(metadata, manifest) || !bytes.Equal(payload, compressed) ||
						candidate.ReleaseID != record.ReleaseID || candidate.ArchiveName != name ||
						candidate.ManifestSHA256 != digest(manifest) || candidate.ArchiveSHA256 != digest(compressed) ||
						candidate.Target != target || candidate.Channel != tc.channel || candidate.Version != version {
						t.Fatalf("candidate lost authenticated coordinates: %+v", candidate)
					}
					if digest(payload) != checksum {
						return errors.New("Native archive checksum mismatch.")
					}
					if tc.defect == "inventory" {
						return errors.New("Unexpected native archive asset inventory.")
					}
					verified = true
					return nil
				}})
			success := (tc.defect == "" || tc.defect == "retired target" || tc.skip && tc.defect == "manifest checksum") && tc.wantRequests > 0
			if (err == nil) != success || verified != (success && !tc.skip) ||
				considered != strings.Contains(tc.wantEvents, "downloaded") ||
				(success && evidence.ReleaseID != record.ReleaseID) || (!success && evidence != (NativeReleaseEvidence{})) ||
				calls != len(want) || strings.Join(events, " ") != tc.wantEvents {
				t.Fatalf("evidence=%+v err=%v verified=%v calls=%d events=%v", evidence, err, verified, calls, events)
			}
		})
	}
}

func TestPrefetchExtensionArchivesBoundsWorkersAndConsumesOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const target = "fixture-target"
	const version = "1.2.3"
	requests := make([]ExtensionArchiveRequest, 5)
	for i := range requests {
		requests[i] = ExtensionArchiveRequest{Product: fmt.Sprintf("fixture-%d", i), Version: version, Target: target, Channel: NativeStable}
	}
	started := make(chan struct{}, len(requests))
	continueDownload := make(chan struct{})
	var lock sync.Mutex
	var active, peak int
	calls := make(map[string]int)
	acquire := func(ctx context.Context, product string, channel NativeChannel, exact, target string,
		observe func(NativeProgress), checks ExtensionArchiveChecks) (NativeReleaseEvidence, error) {
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) <= 0 || time.Until(deadline) > 60*time.Second || observe != nil {
			return NativeReleaseEvidence{}, errors.New("prefetch missed its deadline or emitted progress")
		}
		lock.Lock()
		active++
		peak = max(peak, active)
		calls[product]++
		lock.Unlock()
		defer func() {
			lock.Lock()
			active--
			lock.Unlock()
		}()
		started <- struct{}{}
		select {
		case <-ctx.Done():
			return NativeReleaseEvidence{}, ctx.Err()
		case <-continueDownload:
		}
		evidence := NativeReleaseEvidence{Version: exact, Channel: channel, Target: target, ReleaseID: 17}
		return evidence, checks.Verify(evidence, []byte(product), []byte("archive"))
	}
	done := make(chan []PrefetchedExtensionArchive, 1)
	go func() { done <- PrefetchExtensionArchives(ctx, acquire, requests) }()
	for range 4 {
		select {
		case <-started:
		case <-ctx.Done():
			t.Fatal("fewer than four downloads entered the shared transport")
		}
	}
	close(continueDownload)
	results := <-done
	if peak != 4 || active != 0 || len(results) != len(requests) {
		t.Fatalf("prefetch peak=%d remaining=%d results=%d", peak, active, len(results))
	}
	for i, request := range requests {
		result := results[i]
		if result.Err != nil || result.Acquire == nil || calls[request.Product] != 1 {
			t.Fatalf("prefetch %s: %+v, calls=%d", request.Product, result, calls[request.Product])
		}
		var progress []string
		checks := ExtensionArchiveChecks{Verify: func(_ NativeReleaseEvidence, manifest, archive []byte) error {
			if string(manifest) != request.Product || string(archive) != "archive" {
				t.Fatalf("buffered bytes crossed product boundaries: %s %s", manifest, archive)
			}
			return nil
		}}
		_, err := result.Acquire(ctx, request.Product, request.Channel, request.Version, request.Target,
			func(event NativeProgress) { progress = append(progress, event.Kind) }, checks)
		if err != nil || !reflect.DeepEqual(progress, []string{"selected", "download", "downloaded", "verifying", "verified"}) {
			t.Fatalf("ordered verification = %v (%v)", progress, err)
		}
		if _, err := result.Acquire(ctx, request.Product, request.Channel, request.Version, request.Target, nil, checks); err == nil {
			t.Fatal("prefetched bytes could be consumed twice")
		}
	}
}

func TestPrefetchExtensionArchivesDiscardsBufferedBytesOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	buffered := make(chan struct{})
	requests := []ExtensionArchiveRequest{
		{Product: "ops", Version: "1.2.3", Target: "fixture", Channel: NativeStable},
		{Product: "digest", Version: "1.2.3", Target: "fixture", Channel: NativeStable},
	}
	acquire := func(ctx context.Context, product string, channel NativeChannel, exact, target string,
		_ func(NativeProgress), checks ExtensionArchiveChecks) (NativeReleaseEvidence, error) {
		if product == "ops" {
			evidence := NativeReleaseEvidence{Version: exact, Channel: channel, Target: target, ReleaseID: 17}
			err := checks.Verify(evidence, []byte("manifest"), []byte("archive"))
			close(buffered)
			return evidence, err
		}
		select {
		case <-buffered:
			cancel()
		case <-ctx.Done():
		}
		return NativeReleaseEvidence{}, ctx.Err()
	}
	results := PrefetchExtensionArchives(ctx, acquire, requests)
	if len(results) != len(requests) {
		t.Fatalf("cancellation returned %d results", len(results))
	}
	for _, result := range results {
		if result.Acquire != nil || !errors.Is(result.Err, context.Canceled) {
			t.Fatalf("cancellation retained downloadable bytes: %+v", result)
		}
	}
}

const syntheticActionsCanary = "synthetic-Actions-secret-canary"

type nativeFixtureTransport func(*http.Request) (*http.Response, error)

func (run nativeFixtureTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return run(request)
}

func syntheticActionsHTTPS(t *testing.T, transport nativeFixtureTransport) nativeActionsHTTPS {
	t.Helper()
	client, err := newNativeActionsHTTPS(&http.Client{Transport: transport}, func(key string) (string, bool) {
		switch key {
		case "GH_TOKEN":
			return syntheticActionsCanary, true
		case "GITHUB_TOKEN":
			return "", false
		default:
			t.Fatalf("unexpected credential lookup key")
			return "", false
		}
	})
	if err != nil {
		t.Fatal("synthetic Actions credential refused")
	}
	return client
}

func TestNativeActionsTokenUsesOnlyInjectedEnvironment(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, test := range []struct {
		name, gh, github, want string
	}{
		{"first nonempty token", syntheticActionsCanary, "synthetic-second", syntheticActionsCanary},
		{"empty primary falls through", "", "synthetic-second", "synthetic-second"},
		{"non-UTF8 primary treated as absent", "\xff", "synthetic-second", "synthetic-second"},
		{"exact bound", strings.Repeat("!", 16<<10), "", strings.Repeat("!", 16<<10)},
		{"exceeds bound", strings.Repeat("!", (16<<10)+1), "synthetic-second", ""},
		{"malformed selected token", syntheticActionsCanary + "\n", "synthetic-second", ""},
		{"space is invalid", syntheticActionsCanary + " ", "synthetic-second", ""},
		{"non-ASCII is invalid", "é" + syntheticActionsCanary, "synthetic-second", ""},
		{"missing", "", "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := nativeActionsToken(func(key string) (string, bool) {
				switch key {
				case "GH_TOKEN":
					return test.gh, test.gh != ""
				case "GITHUB_TOKEN":
					return test.github, test.github != ""
				default:
					t.Fatalf("unexpected credential lookup key")
					return "", false
				}
			})
			if got != test.want || (test.want == "" && err != ErrNativePRAuthRequired) ||
				(test.want != "" && err != nil) {
				t.Fatal("unexpected selected credential or refusal")
			}
			if err != nil && strings.Contains(err.Error(), syntheticActionsCanary) {
				t.Fatal("credential leaked in the selection error")
			}
		})
	}
}

func TestNativeActionsHTTPSAuthorizesOnlyAPIAndZIPRedirect(t *testing.T) {
	const api = "https://api.github.com"
	const blob = "https://actions123.blob.core.windows.net/fixture"
	const raw = "https://raw.githubusercontent.com/tmt-ninja/tmt/main/fixture"
	const route = "/repos/tmt-ninja/tmt/actions/artifacts/123/zip"
	const link = "<next>; rel=next"
	var requested []string
	transport := nativeFixtureTransport(func(req *http.Request) (*http.Response, error) {
		requested = append(requested, req.URL.Hostname())
		host := req.URL.Hostname()
		want := ""
		if host == "api.github.com" {
			want = "Bearer " + syntheticActionsCanary
		}
		if req.Header.Get("Authorization") != want {
			t.Fatal("wrong credential scope")
		}
		response := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("data"))}
		if req.URL.Path == route {
			if req.Header.Get("Accept") != "application/vnd.github+json" {
				t.Fatal("wrong Actions ZIP media type")
			}
			response.StatusCode = http.StatusFound
			response.Header.Set("Location", blob)
		}
		if req.URL.Path == "/metadata" {
			response.Header.Set("Link", link)
		}
		return response, nil
	})
	client := syntheticActionsHTTPS(t, transport)
	response, err := client.zip(t.Context(), api+route, 4, nil)
	if err != nil || string(response.body) != "data" || strings.Join(requested, ",") != "api.github.com,actions123.blob.core.windows.net" {
		t.Fatal("authenticated ZIP route did not use the bounded blob redirect")
	}
	response, err = client.get(t.Context(), api+"/metadata", "application/vnd.github+json", 4)
	if err != nil || response.link != link {
		t.Fatal("authenticated metadata discarded the pagination marker")
	}
	if _, err := client.get(t.Context(), raw, "application/json", 4); err != nil {
		t.Fatal("approved anonymous release asset refused")
	}
	if _, err := client.get(t.Context(), api+route, "application/vnd.github+json", 4); err == nil || err.Error() != "redirect location is not approved" {
		t.Fatal("a metadata request enabled Actions blob redirects")
	}
	previous := api + "/repos/pj-tmt/tmt/actions/artifacts/123/zip"
	if _, err := client.zip(t.Context(), previous, 4, nil); err != nil {
		t.Fatal("previous repository ZIP route refused")
	}
	for _, input := range []string{blob, api + route + "?", api + route + "?other=1", api + "/metadata", strings.Replace(api+route, repository, "other/tmt", 1)} {
		count := len(requested)
		if _, err := client.zip(t.Context(), input, 4, nil); err == nil || len(requested) != count {
			t.Fatal("unsupported ZIP route reached the transport")
		}
	}
}

func TestNativeActionsHTTPSBoundsAndRedactsFailures(t *testing.T) {
	const source = "https://api.github.com/repos/tmt-ninja/tmt/actions/artifacts/123/zip"
	for _, test := range []struct {
		name, want string
		status     int
		location   string
		body       io.Reader
		sendError  bool
		count      int
	}{
		{name: "transport error", sendError: true, count: 1, want: "HTTPS release request failed"},
		{name: "read error", status: 200, body: iotest.ErrReader(errors.New(syntheticActionsCanary)), count: 1, want: "could not read release response"},
		{name: "status error", status: 403, body: strings.NewReader(syntheticActionsCanary), count: 1, want: "HTTPS release request returned 403"},
		{name: "unapproved redirect", status: 302, location: "https://outside.invalid/" + syntheticActionsCanary, count: 1, want: "redirect location is not approved"},
		{name: "invalid blob account", status: 302, location: "https://UPPER.blob.core.windows.net/" + syntheticActionsCanary, count: 1, want: "redirect location is not approved"},
		{name: "redirect cap", status: 302, location: source, count: 4, want: "too many HTTPS redirects"},
		{name: "body cap", status: 200, body: strings.NewReader(syntheticActionsCanary), count: 1, want: "release response exceeds its byte bound"},
	} {
		t.Run(test.name, func(t *testing.T) {
			count := 0
			client := syntheticActionsHTTPS(t, func(req *http.Request) (*http.Response, error) {
				count++
				if test.sendError {
					return nil, errors.New(req.Header.Get("Authorization"))
				}
				body := test.body
				if body == nil {
					body = strings.NewReader("")
				}
				return &http.Response{
					StatusCode: test.status, Header: http.Header{"Location": {test.location}},
					Body: io.NopCloser(body),
				}, nil
			})
			got, err := client.zip(t.Context(), source, 4, nil)
			if err == nil || strings.Contains(err.Error(), syntheticActionsCanary) {
				t.Fatal("missing or unredacted transport refusal")
			}
			if len(got.body) != 0 || got.link != "" || count != test.count || err.Error() != test.want {
				t.Fatal("unexpected transport result or bound")
			}
		})
	}
}

func TestPublishedNativeHTTPSDoesNotEnableActionsAuthentication(t *testing.T) {
	client := &http.Client{
		Transport: nativeFixtureTransport(func(req *http.Request) (*http.Response, error) {
			if req.Header.Get("Authorization") != "" {
				t.Fatal("published release request carried credentials")
			}
			return &http.Response{
				StatusCode: 302, Header: http.Header{"Location": {"https://actions123.blob.core.windows.net/fixture"}},
				Body: io.NopCloser(strings.NewReader("")),
			}, nil
		}),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	get := nativeHTTPSGet(client)
	if _, err := get(t.Context(), "https://api.github.com/fixture", "application/json", 4, nil); err == nil || err.Error() != "redirect location is not approved" {
		t.Fatal("published release transport enabled Actions blob redirects")
	}
}

func TestPublishedNativeHTTPRefusalContract(t *testing.T) {
	const download = "https://github.com/tmt-ninja/tmt/releases/download/fixture"
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	for _, test := range []struct {
		name, initial, location, want string
		ctx                           context.Context
		status, calls                 int
		size                          int64
		body                          io.Reader
		sendError                     bool
		sentinel                      error
	}{
		{name: "scheme", initial: "http://github.com/download", want: "release URL is not approved"},
		{name: "credentials in URL", initial: "https://user@github.com/download", want: "release URL is not approved"},
		{name: "fragment", initial: download + "#fragment", want: "release URL is not approved"},
		{name: "port", initial: "https://github.com:444/download", want: "release URL is not approved"},
		{name: "foreign host", initial: "https://example.invalid/download", want: "release URL is not approved"},
		{name: "missing request context", initial: download, want: "invalid native release request"},
		{name: "transport", ctx: t.Context(), sendError: true, calls: 1, want: "HTTPS release request failed"},
		{name: "canceled transport", ctx: canceled, sendError: true, calls: 1, want: "context canceled", sentinel: context.Canceled},
		{name: "redirect without location", ctx: t.Context(), status: 302, calls: 1, want: "redirect has no location"},
		{name: "redirect cap", ctx: t.Context(), status: 302, calls: 4, location: download, want: "too many HTTPS redirects"},
		{name: "relative redirect", ctx: t.Context(), status: 302, calls: 1, location: "/relative", want: "redirect location is not approved"},
		{name: "download origin to API", ctx: t.Context(), status: 302, calls: 1, location: "https://api.github.com/fixture", want: "release download cannot redirect to api.github.com"},
		{name: "404 sentinel", ctx: t.Context(), status: 404, calls: 1, want: "release not found", sentinel: errNativeReleaseNotFound},
		{name: "status", ctx: t.Context(), status: 403, calls: 1, want: "HTTPS release request returned 403"},
		{name: "declared size", ctx: t.Context(), status: 200, calls: 1, size: 5, body: iotest.ErrReader(errors.New("must not read")), want: "release response exceeds its byte bound"},
		{name: "streamed size", ctx: t.Context(), status: 200, calls: 1, size: -1, body: strings.NewReader("12345"), want: "release response exceeds its byte bound"},
		{name: "read error", ctx: t.Context(), status: 200, calls: 1, body: iotest.ErrReader(errors.New("private transport detail")), want: "could not read release response"},
		{name: "canceled read", ctx: canceled, status: 200, calls: 1, body: iotest.ErrReader(errors.New("private transport detail")), want: "context canceled", sentinel: context.Canceled},
	} {
		t.Run(test.name, func(t *testing.T) {
			count := 0
			client := &http.Client{
				Transport: nativeFixtureTransport(func(req *http.Request) (*http.Response, error) {
					count++
					if req.Method != http.MethodGet || req.Header.Get("User-Agent") != "tmt" ||
						req.Header.Get("Accept") != "application/octet-stream" || req.Header.Get("Authorization") != "" {
						t.Fatal("unexpected published request")
					}
					if test.sendError {
						return nil, errors.New("private transport detail")
					}
					body := test.body
					if body == nil {
						body = strings.NewReader("")
					}
					return &http.Response{
						StatusCode: test.status, Header: http.Header{"Location": {test.location}},
						Body: io.NopCloser(body), ContentLength: test.size,
					}, nil
				}),
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}
			initial := test.initial
			if initial == "" {
				initial = download
			}
			got, err := nativeHTTPSGet(client)(test.ctx, initial, "application/octet-stream", 4, nil)
			if count != test.calls || got != nil || err == nil || err.Error() != test.want ||
				test.sentinel != nil && err != test.sentinel {
				t.Fatalf("published refusal = %q, %v, %d requests, want nil, %q, %d", got, err, count, test.want, test.calls)
			}
		})
	}
}

func TestPublishedNativeHTTPProgressAfterRedirect(t *testing.T) {
	const download = "https://github.com/tmt-ninja/tmt/releases/download/fixture"
	for _, test := range []struct {
		name string
		size int64
	}{{"known total", 3}, {"unknown total", -1}} {
		t.Run(test.name, func(t *testing.T) {
			hosts := []string{"github.com", "raw.githubusercontent.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com"}
			var next int
			client := &http.Client{
				Transport: nativeFixtureTransport(func(req *http.Request) (*http.Response, error) {
					if next >= len(hosts) || req.URL.Hostname() != hosts[next] {
						t.Fatal("unexpected published redirect hop")
					}
					next++
					if next == len(hosts) {
						return &http.Response{
							StatusCode: 200, Header: make(http.Header), ContentLength: test.size,
							Body: io.NopCloser(iotest.OneByteReader(strings.NewReader("abc"))),
						}, nil
					}
					return &http.Response{
						StatusCode: 302, Header: http.Header{"Location": {"https://" + hosts[next] + "/fixture"}},
						Body: io.NopCloser(iotest.ErrReader(errors.New("redirect body must not be read"))),
					}, nil
				}),
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			}
			var observed []uint64
			body, err := nativeHTTPSGet(client)(t.Context(), download, "application/octet-stream", 3, func(received uint64, total *uint64) {
				if test.size < 0 && total != nil || test.size >= 0 && (total == nil || *total != uint64(test.size)) {
					t.Fatal("unexpected progress total")
				}
				observed = append(observed, received)
			})
			if err != nil || string(body) != "abc" || next != len(hosts) || !reflect.DeepEqual(observed, []uint64{1, 2, 3}) {
				t.Fatalf("published progress = %v (%v), %d hops, bytes %q", observed, err, next, body)
			}
		})
	}
}

func TestReadLatestAlphaManifestStopsBeforeArchive(t *testing.T) {
	const version = "2.1.3-alpha.4"
	const target = "aarch64-apple-darwin"
	const tag = "v" + version
	const name = "tmt-cli-" + target + ".tar.gz"
	const sourceSHA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	hash := func(body []byte) string { return fmt.Sprintf("%x", sha256.Sum256(body)) }
	payload := []byte("private archive")
	manifest := []byte(fmt.Sprintf(`{"artifacts":{%q:{"kind":"executable-zip","name":%q,"target_triples":[%q],"checksums":{"sha256":%q}}},"releases":[{"app_name":"tmt-cli","app_version":%q,"artifacts":[%q]}]}`,
		name, name, target, hash(payload), version, name))
	identity := nativeIdentity{SchemaVersion: 1, Product: "cli", Tag: tag, Version: version}
	asset := func(name string, bytes []byte) nativeAsset {
		return nativeAsset{Name: name, URL: nativeReleaseURL(repository, tag+"/"+name), SHA256: hash(bytes), Size: len(bytes)}
	}
	record := nativeRecord{nativeIdentity: identity, ReleaseID: 123, SourceSHA: sourceSHA,
		Manifest: asset(nativeManifestName, manifest), Archives: make(map[string]nativeAsset)}
	for _, target := range nativeTargets {
		record.Archives[target] = asset("tmt-cli-"+target+".tar.gz", payload)
	}
	recordBytes, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	recordURL := nativeIndexURL(repository, "records/"+tag+".json")
	pointer := nativePointer{nativeIdentity: identity, Channel: NativeAlpha, Sequence: 1,
		Record: nativeAsset{URL: recordURL, Size: len(recordBytes), SHA256: hash(recordBytes)}}
	pointerBytes, err := json.Marshal(pointer)
	if err != nil {
		t.Fatal(err)
	}
	pointerURL := nativeIndexURL(repository, "channels/cli/alpha.json")
	urls := []string{pointerURL, pointerURL + ".sig", recordURL, record.Manifest.URL}
	keys, sign := signedIndexFixture(t)
	for _, tainted := range []bool{false, true} {
		calls := 0
		source := &NativeSource{keys: keys, get: func(_ context.Context, url, _ string, _ int, _ nativeDownloadObserver) ([]byte, error) {
			if calls >= len(urls) || url != urls[calls] {
				t.Fatalf("unexpected alpha request %d: %s", calls, url)
			}
			body := [][]byte{pointerBytes, sign(indexPointer, pointerBytes), recordBytes, manifest}[calls]
			calls++
			if tainted && calls == 4 {
				body = bytes.Clone(body)
				body[0] = ' '
			}
			return body, nil
		}}
		got, err := source.ReadLatestAlphaManifest(t.Context(), target)
		if calls != 4 {
			t.Fatalf("alpha requests = %d, want 4", calls)
		}
		if tainted {
			if err == nil || !strings.Contains(err.Error(), "size and SHA-256") || got.Bytes != nil {
				t.Fatalf("tainted alpha = %+v, %v", got, err)
			}
		} else if err != nil || got.SourceSHA != sourceSHA || got.ReleaseID != 123 || got.Version != version ||
			got.ManifestSHA256 != hash(manifest) || !bytes.Equal(got.Bytes, manifest) {
			t.Fatalf("alpha evidence = %+v, %v", got, err)
		}
	}
}

func TestPreviewExtensionReadsOnlyAlphaMetadata(t *testing.T) {
	const product = "ops"
	const version = "1.2.3-alpha.1"
	const target = "aarch64-apple-darwin"
	const tag = "tmt-ops-v" + version
	marshal := func(value any) []byte {
		t.Helper()
		body, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		return body
	}
	asset := func(name string, size int) nativeAsset {
		return nativeAsset{Name: name, URL: nativeReleaseURL(repository, tag+"/"+name), Size: size, SHA256: strings.Repeat("a", 64)}
	}
	identity := nativeIdentity{SchemaVersion: 1, Product: product, Tag: tag, Version: version}
	record := nativeRecord{
		nativeIdentity: identity, ReleaseID: 19, SourceSHA: strings.Repeat("b", 40),
		Manifest: asset(nativeManifestName, 12), Archives: make(map[string]nativeAsset),
	}
	for i, triple := range nativeTargets {
		record.Archives[triple] = asset("tmt-ops-"+triple+".tar.gz", 1700+i)
	}
	recordBytes := marshal(record)
	recordURL := nativeIndexURL(repository, "records/"+tag+".json")
	pointerBytes := marshal(nativePointer{
		nativeIdentity: identity, Channel: NativeAlpha, Sequence: 1,
		Record: nativeAsset{URL: recordURL, Size: len(recordBytes), SHA256: fmt.Sprintf("%x", sha256.Sum256(recordBytes))},
	})
	pointerURL := nativeIndexURL(repository, "channels/ops/alpha.json")
	urls := []string{pointerURL, pointerURL + ".sig", recordURL}
	for _, triple := range []string{target, "unsupported"} {
		t.Run(triple, func(t *testing.T) {
			calls := 0
			keys, sign := signedIndexFixture(t)
			source := &NativeSource{keys: keys, get: func(ctx context.Context, url, accept string, limit int, observe nativeDownloadObserver) ([]byte, error) {
				if calls >= len(urls) || url != urls[calls] {
					t.Fatalf("unexpected preview request %d: %s", calls, url)
				}
				if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > 3*time.Second || observe != nil {
					t.Fatal("preview escaped the three-second metadata deadline")
				}
				bodies := [][]byte{pointerBytes, sign(indexPointer, pointerBytes), recordBytes}
				limits := []int{nativePointerLimit, indexSignatureLimit, len(recordBytes)}
				accepts := []string{"application/json", "application/json", "application/octet-stream"}
				if limit != limits[calls] || accept != accepts[calls] {
					t.Fatalf("request %d: accept %q, limit %d", calls, accept, limit)
				}
				calls++
				return bodies[calls-1], nil
			}}
			got, err := source.PreviewExtension(t.Context(), product, triple)
			if calls != 3 {
				t.Fatalf("preview made %d requests, want 3", calls)
			}
			if triple != target {
				if err == nil || err.Error() != "Unsupported release-index target." || got != (NativeExtensionPreview{}) {
					t.Fatalf("unsupported preview = %+v, %v", got, err)
				}
			} else if err != nil || got != (NativeExtensionPreview{Version: version, ArchiveBytes: uint64(record.Archives[target].Size)}) {
				t.Fatalf("preview = %+v, %v", got, err)
			}
		})
	}
}

func TestPageChannelPublication(t *testing.T) {
	for _, channel := range []NativeChannel{NativeAlpha, NativeStable} {
		t.Run(string(channel), func(t *testing.T) {
			source := &NativeSource{sequences: indexSequences{t.TempDir()}}
			failure := errNativeReleaseNotFound
			source.get = func(_ context.Context, address, _ string, _ int, _ nativeDownloadObserver) ([]byte, error) {
				if !strings.HasSuffix(address, "/channels/page/"+string(channel)+".json") {
					t.Fatalf("unexpected fetch %s", address)
				}
				return nil, failure
			}
			check := func(want bool) {
				t.Helper()
				_, err := source.LatestExtensionVersion(t.Context(), "page", channel)
				if err == nil || errors.Is(err, ErrNativePointerMissing) != want {
					t.Fatalf("discovery %v want unpublished=%v", err, want)
				}
				_, err = source.AcquireExtension(t.Context(), "page", channel, "", nativeTargets[0], nil, ExtensionArchiveChecks{Verify: func(NativeReleaseEvidence, []byte, []byte) error { t.Fatal("unexpected archive"); return nil }})
				if err == nil || errors.Is(err, ErrNativePointerMissing) != want {
					t.Fatalf("acquisition %v want unpublished=%v", err, want)
				}
			}
			check(true)
			failure = context.DeadlineExceeded
			check(false)
			failure = errors.New(ErrNativePointerMissing.Error())
			check(false)
			failure = errNativeReleaseNotFound
			if err := source.sequences.accept("page", channel, 1); err != nil {
				t.Fatal(err)
			}
			check(false)
		})
	}
}
