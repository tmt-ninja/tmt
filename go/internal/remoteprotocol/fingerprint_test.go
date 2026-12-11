package remoteprotocol

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"testing"
)

func TestRemoteFingerprintMatchesCanonicalWordListAndBrowserVectors(t *testing.T) {
	// SHA-256 of the native Remote BIP39 English asset, including its final newline.
	const digest = "2f5eed53a4727b4bf8880d8f3f199efc90e58503646d9ff8eff3a2ed3b24dbda"
	if got := fmt.Sprintf("%x", sha256.Sum256([]byte(fingerprintList))); got != digest {
		t.Fatalf("embedded comparison word list SHA-256 = %s, want %s", got, digest)
	}
	data, err := os.ReadFile("../../../extensions/tmt-remote/typescript/remote-client/test/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Fingerprints []struct {
			PublicKey string
			Indexes   [4]uint16
			Words     [4]string
		}
	}
	if err := json.Unmarshal(data, &vectors); err != nil || len(vectors.Fingerprints) == 0 {
		t.Fatalf("invalid vectors: %v", err)
	}
	for _, vector := range vectors.Fingerprints {
		key := [32]byte(signatureFixtureHex(t, vector.PublicKey))
		words, err := FingerprintWords(key)
		if got := FingerprintIndexes(key); got != vector.Indexes || err != nil || words != vector.Words {
			t.Fatalf("fingerprint = %v, %v, %v; want %v, %v", got, words, err, vector.Indexes, vector.Words)
		}
	}
}
