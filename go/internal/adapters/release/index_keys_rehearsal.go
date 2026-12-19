//go:build releaserehearsal

package release

import (
	"encoding/base64"
	"fmt"
	"slices"
)

// rehearsalIndexKey is the one public key, base64url without padding, that a
// rehearsal build trusts besides the production keys. The build injects it
// with -ldflags -X; the throwaway key pair is made inside the rehearsal job
// and its private half never leaves it. The production keys stay trusted so
// the real, already-published releases a proof installs still verify. A
// rehearsal build refuses to start without its key and is never published.
var rehearsalIndexKey string

// pinnedIndexKeys is the rehearsal build's key set: production plus the
// throwaway. Exactly one file per build tag declares it
// (index_keys_production.go is the other).
var pinnedIndexKeys = rehearsalKeySet()

// buildLabel marks every refusal and the version of a rehearsal build.
const buildLabel = " (rehearsal build)"

func rehearsalKeySet() indexKeySet {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(rehearsalIndexKey)
	if err != nil || len(raw) != 32 {
		panic(fmt.Sprintf("rehearsal build: no valid -ldflags public key (%d bytes decoded)", len(raw)))
	}
	set := indexKeySet{keys: slices.Clone(productionIndexKeys.keys), revoked: slices.Clone(productionIndexKeys.revoked)}
	// A standby key verifies like an active one but never signs: the throwaway
	// signs only the rehearsal's own records.
	set.keys = append(set.keys, indexKey{state: indexKeyStandby, public: [32]byte(raw)})
	return set
}

// rehearsalPlainVersion is "1" only in the test CLIs of build-cli.sh --rehearsal: their fixtures
// read `--version` as the version itself. Every refusal still says "(rehearsal build)", and the
// rehearsal CLIs of the release proofs always print the label.
var rehearsalPlainVersion string

// VersionLabel follows the version in `--version`.
var VersionLabel = versionLabel()

func versionLabel() string {
	if rehearsalPlainVersion == "1" {
		return ""
	}
	return buildLabel
}
