package release

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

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
	manifest := []byte(fmt.Sprintf(`{"artifacts":{"%[1]s":{"kind":"executable-zip","name":"%[1]s","target_triples":["%[2]s"],"checksums":{"sha256":"%[3]s"}}},"releases":[{"app_name":"tmt-cli","app_version":"%[4]s","artifacts":["%[1]s"]}]}`,
		archiveName, target, candidateChecksum, version))
	identity := nativeIdentity{SchemaVersion: 1, Product: "cli", Tag: tag, Version: version}
	asset := func(repo, name string, body []byte) nativeAsset {
		return nativeAsset{Name: name, URL: nativeReleaseURL(repo, tag+"/"+name), Size: len(body), SHA256: hash(body)}
	}
	record := nativeRecord{
		nativeIdentity: identity, ReleaseID: 123, SourceSHA: strings.Repeat("f", 40),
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
		nativeIdentity: identity, Channel: NativeAlpha,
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
		{name: "latest rewrites previous repository", wantRequests: []string{pointerPath, recordPath, manifestPath}},
		{name: "exact skips pointer", exact: version, wantRequests: []string{exactPath, manifestPath}},
		{name: "record tampering stops before manifest", adjust: func(routes map[string][]byte) {
			routes[recordPath] = []byte(strings.Replace(string(recordBytes), strings.Repeat("f", 40), strings.Repeat("e", 40), 1))
		}, wantError: "size and SHA-256", wantRequests: []string{pointerPath, recordPath}},
		{name: "manifest tampering stops before archive", adjust: func(routes map[string][]byte) {
			routes[manifestPath] = []byte(strings.Replace(string(manifest), candidateChecksum, strings.Repeat("0", 64), 1))
		}, wantError: "size and SHA-256", wantRequests: []string{pointerPath, recordPath, manifestPath}},
		{name: "pointer cannot select a new origin", adjust: func(routes map[string][]byte) {
			bad := pointer
			bad.Record.URL = "https://example.invalid/" + tag + ".json"
			routes[pointerPath] = marshal(bad)
		}, wantError: "record URL mismatch", wantRequests: []string{pointerPath}},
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
			source := &NativeSource{get: nativeLoopbackGet(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
			}
			mu.Lock()
			defer mu.Unlock()
			if !reflect.DeepEqual(gotPaths, scenario.wantRequests) {
				t.Fatalf("unexpected acquisition, including any archive request: %v, want %v", gotPaths, scenario.wantRequests)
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
	for _, state := range []string{"valid", "wrong product", "changed bytes", "wrong archive", "missing pointer"} {
		t.Run(state, func(t *testing.T) {
			recordBytes := marshal(record)
			if state == "wrong archive" {
				recordBytes = []byte(strings.Replace(string(recordBytes), "tmt-ops-aarch64-apple-darwin.tar.gz", "tmt-cli-aarch64-apple-darwin.tar.gz", 1))
			}
			pointer := nativePointer{nativeIdentity: identity, Channel: NativeStable,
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
			source := &NativeSource{get: func(ctx context.Context, address, accept string, limit int, observe nativeDownloadObserver) ([]byte, error) {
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
				case recordURL:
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
			want := []string{pointerURL, recordURL}
			if state == "wrong product" || state == "missing pointer" {
				want = want[:1]
			}
			if !reflect.DeepEqual(calls, want) {
				t.Fatalf("requests=%q, want %q", calls, want)
			}
		})
	}
}
