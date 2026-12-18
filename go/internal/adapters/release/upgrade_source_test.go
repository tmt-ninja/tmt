//go:build releaseproof && nativecompat && !trial

package release

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// ArchiveSource supplies only the three exact-version downloads. Metadata,
// digest checks and candidate acquisition remain production code.
func ArchiveSource(t *testing.T, version, target string, manifest, archive []byte) *NativeSource {
	t.Helper()
	tag := "v" + version
	asset := func(name string, data []byte) nativeAsset {
		return nativeAsset{Name: name, URL: nativeReleaseURL(repository, tag+"/"+name), Size: len(data), SHA256: fmt.Sprintf("%x", sha256.Sum256(data))}
	}
	record := nativeRecord{nativeIdentity: nativeIdentity{SchemaVersion: 1, Product: "cli", Tag: tag, Version: version}, ReleaseID: 9001, SourceSHA: strings.Repeat("a", 40), Manifest: asset(nativeManifestName, manifest), Archives: map[string]nativeAsset{}}
	for _, triple := range nativeTargets {
		record.Archives[triple] = asset("tmt-cli-"+triple+".tar.gz", archive)
	}
	body, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	recordURL := nativeReleaseURL(repository, tag+"/"+nativeRecordName)
	// Archives under proof are unsigned until publication, so this record is
	// signed by a throwaway key that only this source trusts.
	public, private := testIndexKey(t)
	signatureURL := recordURL + indexSignatureSuffix
	routes := map[string][]byte{recordURL: body, signatureURL: infraSidecar(t, private, indexRecord, body), record.Manifest.URL: manifest, record.Archives[target].URL: archive}
	t.Cleanup(func() {
		if len(routes) != 0 {
			t.Errorf("%d unconsumed release requests", len(routes))
		}
	})
	return &NativeSource{keys: &indexKeySet{keys: []indexKey{{indexKeyActive, public}}}, get: func(ctx context.Context, url, accept string, limit int, _ nativeDownloadObserver) ([]byte, error) {
		want := "application/octet-stream"
		if url == recordURL || url == signatureURL {
			want = "application/json"
		}
		data, ok := routes[url]
		if !ok || accept != want || len(data) > limit || ctx.Err() != nil {
			return nil, fmt.Errorf("unexpected acquisition %s (%s, limit %d)", url, accept, limit)
		}
		delete(routes, url)
		return data, nil
	}}
}
