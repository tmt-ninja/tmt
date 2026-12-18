package install

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/release"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

const (
	fixturePRToken         = "synthetic-PR-credential"
	fixturePRSecondToken   = "synthetic-secondary"
	fixturePRPullRoute     = "pulls/42"
	fixturePRTimelineRoute = "issues/42/timeline?per_page=100&page=1"
	fixturePRInventory42   = "actions/artifacts?name=tmt-pr-rc-catalog-v2-pr42&per_page=100&page=1"
	fixturePRRunRoute      = "actions/runs/9001"
	fixturePRCatalogRoute  = "actions/artifacts/8201"
	fixturePRCatalogBlob   = "https://fixture.blob.core.windows.net/container/catalog.zip?signature=synthetic"
	fixturePRPayloadBlob   = "https://fixture.blob.core.windows.net/container/payload.zip?signature=synthetic"
)

// nativePRResolverWorld is one PR 42 candidate as the Actions API and the
// public alpha index serve it. Nothing in it leaves the process.
type nativePRResolverWorld struct {
	catalog           nativePRCatalog
	candidate         nativePRCandidate
	archive, manifest []byte
	payloadRoute      string
	known, public     map[string][]byte
	alpha             release.NativeAlphaManifest
}

// fixtureNativePRResolverWorld serves a candidate at the current Core schema
// beside a latest alpha at alphaSchema.
func fixtureNativePRResolverWorld(t *testing.T, alphaSchema uint32) nativePRResolverWorld {
	t.Helper()
	payloadRoute := fmt.Sprintf("actions/artifacts/%d", fixturePRLinuxCLIPayload)
	catalog := fixturePRCatalogDocument()
	pull := []byte(strings.Replace(fixtureNativePRPull, "234", "42", 1))
	timeline := []byte("[" + fixtureNativePREnabled + "]")
	epoch, err := nativePREligibilityFromAPI(pull, timeline)
	if err != nil {
		t.Fatal(err)
	}
	catalog.Eligibility = epoch
	catalog.PublishedAtMS, catalog.ExpiresAtMS = epoch.EnabledAtMS, epoch.EnabledAtMS+60000
	candidate := &catalog.Candidates[len(nativePRTargets)-1]
	archive := []byte("synthetic archive")
	candidate.Archive.Bytes, candidate.Archive.SHA256 = uint64(len(archive)), nativePRDigest(archive)
	candidate.ApplicationSchema.Databases = []nativePRDatabaseSchema{{Domain: "tmt-core-db", Version: uint32(storage.SchemaVersion)}}
	// A product's candidates share one verified application schema.
	for i := range catalog.Candidates {
		if catalog.Candidates[i].Product == candidate.Product {
			catalog.Candidates[i].ApplicationSchema = candidate.ApplicationSchema
		}
	}
	manifest := fixturePRAdmissionManifest(t, *candidate, candidate.Version, candidate.ApplicationSchema)
	candidate.DistManifest.Bytes, candidate.DistManifest.SHA256 = uint64(len(manifest)), nativePRDigest(manifest)
	payloadZIP := fixtureNativePRPayloadZIP(t, candidate.DistManifest, candidate.Archive, manifest, archive)
	candidate.PayloadArtifact.ZipBytes, candidate.PayloadArtifact.ZipSHA256 = uint64(len(payloadZIP)), nativePRDigest(payloadZIP)
	raw, err := json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	catalogZIP := fixturePRCatalogZIP(t, "catalog.json", 0, 0644, raw, false)
	catalogMetadata := fixturePRArtifact(8201, 9001, "tmt-pr-rc-catalog-v2-pr42", uint64(len(catalogZIP)), nativePRDigest(catalogZIP))
	payloadMetadata := fixturePRArtifact(candidate.PayloadArtifact.ID, 9001, candidate.PayloadArtifact.Name,
		uint64(len(payloadZIP)), nativePRDigest(payloadZIP))
	alpha := *candidate
	alpha.ApplicationSchema.Databases = []nativePRDatabaseSchema{{Domain: "tmt-core-db", Version: alphaSchema}}
	known := map[string][]byte{
		fixturePRPullRoute: pull, fixturePRTimelineRoute: timeline, fixturePRInventory42: []byte(fixturePRInventory(catalogMetadata)),
		fixturePRRunRoute: []byte(fixturePRRun(9001, nativePRWorkflowID)), fixturePRCatalogRoute: []byte(catalogMetadata),
		payloadRoute: []byte(payloadMetadata), fixturePRWorkflowRoute: []byte(`{"id":380603134,"path":".github/workflows/pr-rc.yml"}`),
	}
	public := map[string][]byte{fixturePRCatalogBlob: catalogZIP, fixturePRPayloadBlob: payloadZIP}
	return nativePRResolverWorld{catalog: catalog, candidate: *candidate, archive: archive, manifest: manifest,
		payloadRoute: payloadRoute, known: known, public: public, alpha: fixtureNativePRAlpha(t, alpha)}
}

// readAlpha serves the world's latest alpha as release returns it once its
// signature verified; release's own tests cover that read.
func (w nativePRResolverWorld) readAlpha(_ context.Context, target string) (release.NativeAlphaManifest, error) {
	if target != w.candidate.Target {
		return release.NativeAlphaManifest{}, errors.New("unexpected alpha target " + target)
	}
	return w.alpha, nil
}

// client serves the world by URL; the credential only reaches API hops.
func (w nativePRResolverWorld) client(t *testing.T, observe func(string)) *http.Client {
	t.Helper()
	return &http.Client{Transport: nativePRFixtureTransport(func(request *http.Request) (*http.Response, error) {
		raw := request.URL.String()
		if observe != nil {
			observe(raw)
		}
		route, isAPI := strings.CutPrefix(raw, nativePRAPIRoot+"/")
		wantAuth := ""
		if isAPI {
			wantAuth = "Bearer " + fixturePRToken
		}
		if request.Method != http.MethodGet || request.Header.Get("Authorization") != wantAuth {
			t.Errorf("unexpected method or credential for %s", raw)
		}
		header := make(http.Header)
		status := http.StatusOK
		body, ok := w.public[raw]
		switch {
		case route == fixturePRCatalogRoute+"/zip":
			status, ok = http.StatusFound, true
			header.Set("Location", fixturePRCatalogBlob)
		case route == w.payloadRoute+"/zip":
			status, ok = http.StatusFound, true
			header.Set("Location", fixturePRPayloadBlob)
		case isAPI:
			body, ok = w.known[route]
		}
		if !ok {
			t.Errorf("unexpected synthetic request: %s", raw)
			status = http.StatusNotFound
		}
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: int64(len(body))}, nil
	})}
}

func fixtureNativePRLookup(t *testing.T) home.Env {
	return func(key string) (string, bool) {
		switch key {
		case "GH_TOKEN":
			return fixturePRToken, true
		case "GITHUB_TOKEN":
			return fixturePRSecondToken, true
		default:
			t.Fatal("unexpected credential key")
			return "", false
		}
	}
}
