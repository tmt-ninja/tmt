package release

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json/v2"
)

// indexKeyState says why a release-index key is pinned. Active and standby
// keys both verify: a standby key signs only after a rotation, and every
// binary that pins it must already accept its signatures then.
type indexKeyState string

const (
	indexKeyActive  indexKeyState = "active"
	indexKeyStandby indexKeyState = "standby"
	indexKeyRevoked indexKeyState = "revoked"
)

type indexKey struct {
	state  indexKeyState
	public [32]byte
}

// indexKeySet is the trust anchor for release-index signatures. A revoked key
// ID is refused even when the key is still listed.
type indexKeySet struct {
	keys    []indexKey
	revoked []string
}

// productionIndexKeys is the only production key set; every build pins it. Changing it needs the
// owner's approval in a pull request; the architecture test records the
// reviewed key IDs.
//
// The active key is the owner's release key, provisioned on 2026-12-18
// (SPKI PEM MCowBQYDK2VwAyEAGIsvCF9DqC44zqGWBsnnayBcA3Vx7onCbSR+dA9St6Y=).
// No standby key exists yet; provisioning one is a follow-up on #8009.
var productionIndexKeys = indexKeySet{
	keys: []indexKey{{state: indexKeyActive, public: [32]byte{
		0x18, 0x8b, 0x2f, 0x08, 0x5f, 0x43, 0xa8, 0x2e, 0x38, 0xce, 0xa1, 0x96, 0x06, 0xc9, 0xe7, 0x6b,
		0x20, 0x5c, 0x03, 0x75, 0x71, 0xee, 0x89, 0xc2, 0x6d, 0x24, 0x7e, 0x74, 0x0f, 0x52, 0xb7, 0xa6,
	}}},
}

// indexKeyID is the first 16 lowercase hex digits of the key's SHA-256.
func indexKeyID(public [32]byte) string {
	sum := sha256.Sum256(public[:])
	return hex.EncodeToString(sum[:8])
}

// lookup returns the trusted key named by id, or false when id is unknown
// or revoked.
func (set indexKeySet) lookup(id string) ([32]byte, bool) {
	for _, revoked := range set.revoked {
		if revoked == id {
			return [32]byte{}, false
		}
	}
	for _, key := range set.keys {
		if indexKeyID(key.public) == id {
			return key.public, true
		}
	}
	return [32]byte{}, false
}

type indexKeyEntry struct {
	KeyID     string        `json:"keyId"`
	PublicKey string        `json:"publicKey,omitempty"`
	State     indexKeyState `json:"state"`
}

// IndexKeysDocument is the pinned set as the private release-index-keys
// helper prints it for the signing workflow's self-check. Revoked entries
// carry only their key ID.
func IndexKeysDocument() ([]byte, error) {
	entries := []indexKeyEntry{}
	for _, key := range pinnedIndexKeys.keys {
		entries = append(entries, indexKeyEntry{KeyID: indexKeyID(key.public),
			PublicKey: base64.RawURLEncoding.EncodeToString(key.public[:]), State: key.state})
	}
	for _, id := range pinnedIndexKeys.revoked {
		entries = append(entries, indexKeyEntry{KeyID: id, State: indexKeyRevoked})
	}
	return json.Marshal(struct {
		SchemaVersion uint64          `json:"schemaVersion"`
		Keys          []indexKeyEntry `json:"keys"`
	}{1, entries})
}
