package release

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// signedChain is one CLI alpha release as the signing workflow (#8049)
// publishes it: pointer, record and their sidecars. Routes absent from the
// map answer 404, as a release from before signing does for its .sig.
type signedChain struct {
	pointerURL, recordURL, exactURL string
	routes                          map[string][]byte
	requests                        []string
	failing                         string
}

const signedChainVersion = "2.1.3-alpha.4"

func newSignedChain(t *testing.T, private ed25519.PrivateKey, sequence *uint64) *signedChain {
	t.Helper()
	tag := "v" + signedChainVersion
	asset := func(name string) nativeAsset {
		return nativeAsset{Name: name, URL: nativeReleaseURL(repository, tag+"/"+name), Size: 1, SHA256: strings.Repeat("a", 64)}
	}
	identity := nativeIdentity{SchemaVersion: 1, Product: "cli", Tag: tag, Version: signedChainVersion}
	record := nativeRecord{nativeIdentity: identity, ReleaseID: 41, SourceSHA: strings.Repeat("b", 40),
		Manifest: asset(nativeManifestName), Archives: map[string]nativeAsset{}}
	for _, target := range nativeTargets {
		record.Archives[target] = asset("tmt-cli-" + target + ".tar.gz")
	}
	recordBytes, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	chain := &signedChain{
		pointerURL: nativeIndexURL(repository, "channels/cli/alpha.json"),
		recordURL:  nativeIndexURL(repository, "records/"+tag+".json"),
		exactURL:   nativeReleaseURL(repository, tag+"/"+nativeRecordName),
	}
	pointerBytes, err := json.Marshal(nativePointer{nativeIdentity: identity, Channel: NativeAlpha, Sequence: sequence,
		Record: nativeAsset{URL: chain.recordURL, Size: len(recordBytes), SHA256: fmt.Sprintf("%x", sha256.Sum256(recordBytes))}})
	if err != nil {
		t.Fatal(err)
	}
	chain.routes = map[string][]byte{chain.pointerURL: pointerBytes, chain.recordURL: recordBytes, chain.exactURL: recordBytes}
	if private != nil {
		chain.routes[chain.pointerURL+".sig"] = infraSidecar(t, private, indexPointer, pointerBytes)
		chain.routes[chain.recordURL+".sig"] = infraSidecar(t, private, indexRecord, recordBytes)
		chain.routes[chain.exactURL+".sig"] = infraSidecar(t, private, indexRecord, recordBytes)
	}
	return chain
}

// infraSidecar is the exact byte form #8049's indexSignatureBytes writes:
// JSON.stringify of {schemaVersion, keyId, signature} and a newline.
func infraSidecar(t *testing.T, private ed25519.PrivateKey, kind indexDocumentKind, document []byte) []byte {
	return append(signIndex(t, private, kind, document), '\n')
}

func (c *signedChain) source(keys indexKeySet, stateDir string) *NativeSource {
	return &NativeSource{keys: &keys, sequences: indexSequences{stateDir}, get: func(_ context.Context, url, _ string, limit int, _ nativeDownloadObserver) ([]byte, error) {
		c.requests = append(c.requests, url)
		if url == c.failing {
			return nil, errors.New("connection reset")
		}
		body, ok := c.routes[url]
		if !ok {
			return nil, errNativeReleaseNotFound
		}
		if len(body) > limit {
			return nil, errors.New("response exceeds its bound")
		}
		return body, nil
	}}
}

func sequencePointer(n uint64) *uint64 { return &n }

func storedSequence(t *testing.T, dir string) string {
	t.Helper()
	raw, err := os.ReadFile(indexSequences{dir}.path("cli", NativeAlpha))
	if errors.Is(err, os.ErrNotExist) {
		return "none"
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestSignedPointerAuthenticatesTheChainAndKeepsItsSequence(t *testing.T) {
	public, private := testIndexKey(t)
	keys := indexKeySet{keys: []indexKey{{indexKeyActive, public}}}
	dir := t.TempDir()
	chain := newSignedChain(t, private, sequencePointer(7))
	record, err := chain.source(keys, dir).productRecord(t.Context(), "cli", NativeAlpha, "")
	if err != nil || record.Version != signedChainVersion {
		t.Fatalf("signed chain = %+v, %v", record, err)
	}
	// The pointer's signature covers the record through its digest, so the
	// record's own sidecar is not read on the channel path.
	if want := []string{chain.pointerURL, chain.pointerURL + ".sig", chain.recordURL}; !slices.Equal(chain.requests, want) {
		t.Fatalf("requests = %q, want %q", chain.requests, want)
	}
	if got := storedSequence(t, dir); got != "7\n" {
		t.Fatalf("stored sequence = %q", got)
	}
	exact, err := chain.source(keys, dir).productRecord(t.Context(), "cli", NativeAlpha, signedChainVersion)
	if err != nil || exact.Version != signedChainVersion {
		t.Fatalf("signed exact record = %+v, %v", exact, err)
	}
}

// This release tolerates documents published before signing; the next one
// refuses them (#8009 phase 3). A published sidecar is never optional.
func TestUnsignedIndexIsToleratedDuringTheTransition(t *testing.T) {
	public, _ := testIndexKey(t)
	keys := indexKeySet{keys: []indexKey{{indexKeyActive, public}}}
	dir := t.TempDir()
	if err := (indexSequences{dir}).accept("cli", NativeAlpha, 9); err != nil {
		t.Fatal(err)
	}
	for _, sequence := range []*uint64{nil, sequencePointer(2)} {
		chain := newSignedChain(t, nil, sequence)
		if _, err := chain.source(keys, dir).productRecord(t.Context(), "cli", NativeAlpha, ""); err != nil {
			t.Fatalf("unsigned pointer (sequence %v): %v", sequence, err)
		}
		if _, err := chain.source(keys, dir).productRecord(t.Context(), "cli", NativeAlpha, signedChainVersion); err != nil {
			t.Fatalf("unsigned exact record: %v", err)
		}
	}
	// An unauthenticated sequence never moves the stored one.
	if got := storedSequence(t, dir); got != "9\n" {
		t.Fatalf("stored sequence = %q", got)
	}
}

func TestPublishedIndexSignatureMustVerify(t *testing.T) {
	public, private := testIndexKey(t)
	_, stranger := testIndexKey(t)
	keys := indexKeySet{keys: []indexKey{{indexKeyActive, public}}}
	revoked := indexKeySet{keys: keys.keys, revoked: []string{indexKeyID(public)}}
	for _, tc := range []struct {
		name   string
		exact  bool
		keys   indexKeySet
		tamper func(*testing.T, *signedChain)
		code   string
		error  string
	}{
		{name: "pointer byte changed after signing", tamper: func(_ *testing.T, c *signedChain) {
			c.routes[c.pointerURL] = bytes.Replace(c.routes[c.pointerURL], []byte(`"sequence":3`), []byte(`"sequence":4`), 1)
		}, code: CodeReleaseSignatureInvalid},
		{name: "record signature presented for the pointer", tamper: func(t *testing.T, c *signedChain) {
			c.routes[c.pointerURL+".sig"] = infraSidecar(t, private, indexRecord, c.routes[c.pointerURL])
		}, code: CodeReleaseSignatureInvalid},
		{name: "pointer signed by an unknown key", tamper: func(t *testing.T, c *signedChain) {
			c.routes[c.pointerURL+".sig"] = infraSidecar(t, stranger, indexPointer, c.routes[c.pointerURL])
		}, code: CodeReleaseKeyUntrusted},
		{name: "pointer signed by a revoked key", keys: revoked, code: CodeReleaseKeyUntrusted},
		{name: "malformed sidecar", tamper: func(_ *testing.T, c *signedChain) {
			c.routes[c.pointerURL+".sig"] = []byte(`{"schemaVersion":1}`)
		}, code: CodeReleaseSignatureInvalid},
		{name: "oversized sidecar", tamper: func(_ *testing.T, c *signedChain) {
			c.routes[c.pointerURL+".sig"] = bytes.Repeat([]byte(" "), indexSignatureLimit+1)
		}, error: "Could not read the release-index signature for tmt alpha"},
		{name: "unreadable sidecar is not a missing one", tamper: func(_ *testing.T, c *signedChain) {
			c.failing = c.pointerURL + ".sig"
		}, error: "Could not read the release-index signature for tmt alpha"},
		{name: "signed pointer without a sequence", tamper: func(t *testing.T, c *signedChain) {
			unsequenced := newSignedChain(t, private, nil)
			c.routes[c.pointerURL], c.routes[c.pointerURL+".sig"] = unsequenced.routes[c.pointerURL], unsequenced.routes[c.pointerURL+".sig"]
		}, error: "Invalid release index pointer sequence."},
		{name: "pointer signature presented for an exact record", exact: true, tamper: func(t *testing.T, c *signedChain) {
			c.routes[c.exactURL+".sig"] = infraSidecar(t, private, indexPointer, c.routes[c.exactURL])
		}, code: CodeReleaseSignatureInvalid},
		{name: "exact record byte changed after signing", exact: true, tamper: func(_ *testing.T, c *signedChain) {
			c.routes[c.exactURL] = bytes.Replace(c.routes[c.exactURL], []byte(`"releaseId":41`), []byte(`"releaseId":42`), 1)
		}, code: CodeReleaseSignatureInvalid},
	} {
		t.Run(tc.name, func(t *testing.T) {
			chain := newSignedChain(t, private, sequencePointer(3))
			if tc.tamper != nil {
				tc.tamper(t, chain)
			}
			set := keys
			if tc.keys.keys != nil {
				set = tc.keys
			}
			dir := t.TempDir()
			exact, document := "", chain.pointerURL
			if tc.exact {
				exact, document = signedChainVersion, chain.exactURL
			}
			record, err := chain.source(set, dir).productRecord(t.Context(), "cli", NativeAlpha, exact)
			if tc.code != "" {
				var refusal *IndexAuthenticationError
				if !errors.As(err, &refusal) || refusal.Code != tc.code || !strings.Contains(err.Error(), "could not be authenticated") {
					t.Fatalf("got %v, want %s", err, tc.code)
				}
				if code, ok := IndexRefusalCode(fmt.Errorf("wrapped: %w", err)); !ok || code != tc.code {
					t.Fatalf("envelope code = %q, %t", code, ok)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.error) {
				t.Fatalf("got %v, want %q", err, tc.error)
			}
			if record.Version != "" {
				t.Fatalf("refused document was used: %+v", record)
			}
			// Nothing past the refused document and its sidecar is read.
			if want := []string{document, document + ".sig"}; !slices.Equal(chain.requests, want) {
				t.Fatalf("requests = %q, want %q", chain.requests, want)
			}
			if got := storedSequence(t, dir); got != "none" {
				t.Fatalf("a refused chain stored sequence %q", got)
			}
		})
	}
}

func TestSignedPointerRollbackRefuses(t *testing.T) {
	public, private := testIndexKey(t)
	keys := indexKeySet{keys: []indexKey{{indexKeyActive, public}}}
	dir := t.TempDir()
	if err := (indexSequences{dir}).accept("cli", NativeAlpha, 5); err != nil {
		t.Fatal(err)
	}
	older := newSignedChain(t, private, sequencePointer(4))
	_, err := older.source(keys, dir).productRecord(t.Context(), "cli", NativeAlpha, "")
	if code, _ := IndexRefusalCode(err); code != CodeReleaseIndexRollback || !strings.Contains(err.Error(), "sequence 4 is older than 5") {
		t.Fatalf("older pointer: %v", err)
	}
	if len(older.requests) != 2 {
		t.Fatalf("a rolled-back pointer read on: %q", older.requests)
	}
	for _, sequence := range []uint64{5, 6} {
		if _, err := newSignedChain(t, private, &sequence).source(keys, dir).productRecord(t.Context(), "cli", NativeAlpha, ""); err != nil {
			t.Fatalf("sequence %d: %v", sequence, err)
		}
	}
	// A newer pointer whose record fails is not accepted.
	broken := newSignedChain(t, private, sequencePointer(8))
	broken.routes[broken.recordURL] = bytes.Replace(broken.routes[broken.recordURL], []byte(`"releaseId":41`), []byte(`"releaseId":42`), 1)
	if _, err := broken.source(keys, dir).productRecord(t.Context(), "cli", NativeAlpha, ""); err == nil {
		t.Fatal("a changed record was accepted")
	}
	if got := storedSequence(t, dir); got != "6\n" {
		t.Fatalf("stored sequence = %q, want 6", got)
	}
	path := indexSequences{dir}.path("cli", NativeAlpha)
	if err := os.WriteFile(path, []byte("six\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := newSignedChain(t, private, sequencePointer(9)).source(keys, dir).productRecord(t.Context(), "cli", NativeAlpha, ""); err == nil ||
		!strings.Contains(err.Error(), filepath.Base(path)) {
		t.Fatalf("unreadable stored sequence: %v", err)
	}
}
