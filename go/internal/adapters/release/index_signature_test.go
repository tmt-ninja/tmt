package release

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json/v2"
	"encoding/pem"
	"errors"
	"slices"
	"strings"
	"testing"
)

// Each test generates its own key pair; no test key is a constant.
func testIndexKey(t *testing.T) ([32]byte, ed25519.PrivateKey) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	return [32]byte(public), private
}

// signedIndexFixture is a throwaway trusted key set and the signer that makes
// the sidecars it accepts, in the form the signing workflow publishes.
func signedIndexFixture(t *testing.T) (*indexKeySet, func(indexDocumentKind, []byte) []byte) {
	t.Helper()
	public, private := testIndexKey(t)
	return &indexKeySet{keys: []indexKey{{indexKeyActive, public}}}, func(kind indexDocumentKind, document []byte) []byte {
		return infraSidecar(t, private, kind, document)
	}
}

func signIndex(t *testing.T, private ed25519.PrivateKey, kind indexDocumentKind, document []byte) []byte {
	t.Helper()
	sidecar, err := json.Marshal(indexSignature{SchemaVersion: 1, KeyID: indexKeyID([32]byte(private.Public().(ed25519.PublicKey))),
		Signature: base64.RawURLEncoding.EncodeToString(ed25519.Sign(private, indexSignedMessage(kind, document)))})
	if err != nil {
		t.Fatal(err)
	}
	return sidecar
}

func requireIndexRefusal(t *testing.T, err error, code string) {
	t.Helper()
	var refusal *IndexAuthenticationError
	if !errors.As(err, &refusal) || refusal.Code != code {
		t.Fatalf("got %v, want %s", err, code)
	}
	if message := err.Error(); !strings.Contains(message, "tmt v1.2.3 record") || !strings.Contains(message, "could not be authenticated") ||
		strings.Contains(strings.ToLower(message), "skip") || strings.Contains(message, "--") {
		t.Fatalf("refusal wording %q", message)
	}
}

func TestIndexSignatureAcceptsExactDocumentsFromTrustedKeys(t *testing.T) {
	active, activePrivate := testIndexKey(t)
	standby, standbyPrivate := testIndexKey(t)
	set := indexKeySet{keys: []indexKey{{indexKeyActive, active}, {indexKeyStandby, standby}}}
	document := []byte(`{"schemaVersion":1,"product":"cli"}`)
	for _, kind := range []indexDocumentKind{indexPointer, indexRecord} {
		for _, private := range []ed25519.PrivateKey{activePrivate, standbyPrivate} {
			if err := set.verify(kind, "tmt v1.2.3 record", document, signIndex(t, private, kind, document)); err != nil {
				t.Fatalf("%s: %v", kind, err)
			}
		}
	}
}

func TestIndexSignatureRefusals(t *testing.T) {
	public, private := testIndexKey(t)
	_, stranger := testIndexKey(t)
	set := indexKeySet{keys: []indexKey{{indexKeyActive, public}}}
	document := []byte(`{"schemaVersion":1,"product":"cli","version":"1.2.3"}`)
	good := signIndex(t, private, indexRecord, document)
	var parsed indexSignature
	if err := json.Unmarshal(good, &parsed); err != nil {
		t.Fatal(err)
	}
	sidecar := func(edit func(map[string]any)) []byte {
		fields := map[string]any{"schemaVersion": 1, "keyId": parsed.KeyID, "signature": parsed.Signature}
		edit(fields)
		data, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	raw, _ := base64.RawURLEncoding.DecodeString(parsed.Signature)
	corrupted := bytes.Clone(raw)
	corrupted[40] ^= 1
	flipped := bytes.Clone(document)
	flipped[3] ^= 1
	revoked := set
	revoked.revoked = []string{parsed.KeyID}
	for _, tc := range []struct {
		name                string
		set                 indexKeySet
		kind                indexDocumentKind
		document, signature []byte
		code                string
	}{
		{"missing sidecar", set, indexRecord, document, nil, CodeReleaseSignatureMissing},
		{"corrupted signature", set, indexRecord, document,
			sidecar(func(f map[string]any) { f["signature"] = base64.RawURLEncoding.EncodeToString(corrupted) }), CodeReleaseSignatureInvalid},
		{"one flipped document byte", set, indexRecord, flipped, good, CodeReleaseSignatureInvalid},
		{"unknown key", set, indexRecord, document, signIndex(t, stranger, indexRecord, document), CodeReleaseKeyUntrusted},
		{"revoked key", revoked, indexRecord, document, good, CodeReleaseKeyUntrusted},
		{"pointer signature as record", set, indexRecord, document, signIndex(t, private, indexPointer, document), CodeReleaseSignatureInvalid},
		{"record signature as pointer", set, indexPointer, document, good, CodeReleaseSignatureInvalid},
		{"empty sidecar", set, indexRecord, document, []byte{}, CodeReleaseSignatureInvalid},
		{"not JSON", set, indexRecord, document, []byte("signature"), CodeReleaseSignatureInvalid},
		{"unknown member", set, indexRecord, document, sidecar(func(f map[string]any) { f["algorithm"] = "none" }), CodeReleaseSignatureInvalid},
		{"schema 2", set, indexRecord, document, sidecar(func(f map[string]any) { f["schemaVersion"] = 2 }), CodeReleaseSignatureInvalid},
		{"uppercase key ID", set, indexRecord, document, sidecar(func(f map[string]any) { f["keyId"] = strings.ToUpper(parsed.KeyID) }), CodeReleaseSignatureInvalid},
		{"padded base64", set, indexRecord, document,
			sidecar(func(f map[string]any) { f["signature"] = base64.URLEncoding.EncodeToString(raw) }), CodeReleaseSignatureInvalid},
		{"short signature", set, indexRecord, document,
			sidecar(func(f map[string]any) { f["signature"] = base64.RawURLEncoding.EncodeToString(raw[:63]) }), CodeReleaseSignatureInvalid},
		{"oversized sidecar", set, indexRecord, document,
			append(bytes.Clone(good), bytes.Repeat([]byte(" "), indexSignatureLimit)...), CodeReleaseSignatureInvalid},
		{"no keys pinned", indexKeySet{}, indexRecord, document, good, CodeReleaseKeyUntrusted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requireIndexRefusal(t, tc.set.verify(tc.kind, "tmt v1.2.3 record", tc.document, tc.signature), tc.code)
		})
	}
}

const ownerReleaseKeyPEM = `-----BEGIN PUBLIC KEY-----
MCowBQYDK2VwAyEAGIsvCF9DqC44zqGWBsnnayBcA3Vx7onCbSR+dA9St6Y=
-----END PUBLIC KEY-----
`

// The pinned set is reviewed: one active key, decoded from the owner's PEM,
// and no standby key until the owner provisions one.
func TestPinnedIndexKeysAreTheReviewedOwnerKey(t *testing.T) {
	block, rest := pem.Decode([]byte(ownerReleaseKeyPEM))
	if block == nil || block.Type != "PUBLIC KEY" || len(rest) != 0 {
		t.Fatal("owner PEM does not decode")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	public, ok := parsed.(ed25519.PublicKey)
	if err != nil || !ok {
		t.Fatalf("owner key is not Ed25519: %v", err)
	}
	if len(pinnedIndexKeys.keys) != 1 || pinnedIndexKeys.keys[0].state != indexKeyActive ||
		!bytes.Equal(pinnedIndexKeys.keys[0].public[:], public) || len(pinnedIndexKeys.revoked) != 0 {
		t.Fatalf("pinned set %+v differs from the reviewed owner key", pinnedIndexKeys)
	}
	if id := indexKeyID(pinnedIndexKeys.keys[0].public); id != "375a6ff9ac0c460f" {
		t.Fatalf("key ID %s", id)
	}
	if _, trusted := pinnedIndexKeys.lookup("375a6ff9ac0c460f"); !trusted {
		t.Fatal("the active key is not trusted")
	}
}

func TestIndexKeysDocumentForTheSigningWorkflow(t *testing.T) {
	document, err := IndexKeysDocument()
	if err != nil {
		t.Fatal(err)
	}
	want := `{"schemaVersion":1,"keys":[{"keyId":"375a6ff9ac0c460f","publicKey":"GIsvCF9DqC44zqGWBsnnayBcA3Vx7onCbSR-dA9St6Y","state":"active"}]}`
	if string(document) != want {
		t.Fatalf("document %s", document)
	}
	saved := pinnedIndexKeys
	t.Cleanup(func() { pinnedIndexKeys = saved })
	standby, _ := testIndexKey(t)
	pinnedIndexKeys.keys = append(slices.Clone(saved.keys), indexKey{indexKeyStandby, standby})
	pinnedIndexKeys.revoked = []string{"0123456789abcdef"}
	document, err = IndexKeysDocument()
	if err != nil {
		t.Fatal(err)
	}
	var shown struct {
		Keys []indexKeyEntry `json:"keys"`
	}
	if err := json.Unmarshal(document, &shown); err != nil || len(shown.Keys) != 3 ||
		shown.Keys[1].State != indexKeyStandby || shown.Keys[1].KeyID != indexKeyID(standby) ||
		shown.Keys[2] != (indexKeyEntry{KeyID: "0123456789abcdef", State: indexKeyRevoked}) {
		t.Fatalf("document %s", document)
	}
}
