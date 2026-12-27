package colabmodel

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base32"
	"sync"

	"filippo.io/edwards25519"
)

const verifiedLimit = 16_384

var spaceEncoding = base32.NewEncoding("abcdefghijklmnopqrstuvwxyz234567").WithPadding(base32.NoPadding)

var verifiedSignatures = struct {
	sync.Mutex
	keys map[[32]byte]struct{}
}{keys: make(map[[32]byte]struct{})}

// ValidSigningKey checks point admission independent of any signature.
// SetBytes accepts some noncanonical encodings, so compare the canonical bytes
// before excluding small-order points. Mixed-order points remain eligible.
func ValidSigningKey(raw []byte) bool {
	point, err := new(edwards25519.Point).SetBytes(raw)
	if err != nil || !bytes.Equal(point.Bytes(), raw) {
		return false
	}
	return new(edwards25519.Point).MultByCofactor(point).Equal(edwards25519.NewIdentityPoint()) == 0
}

func VerifySignature(public, input, signature []byte) bool {
	if !ValidSigningKey(public) || len(signature) != ed25519.SignatureSize {
		return false
	}
	data, err := frame([]byte("tmt-colab-verified-signature-v1"), public, input, signature)
	if err != nil {
		return false
	}
	hash := sha256.Sum256(data)
	verifiedSignatures.Lock()
	_, verified := verifiedSignatures.keys[hash]
	verifiedSignatures.Unlock()
	if verified {
		return true
	}
	// Native verify_strict checks both points against small-order encodings.
	// Go verifies the cofactorless equation and the canonical scalar.
	if !ValidSigningKey(signature[:32]) || !ed25519.Verify(ed25519.PublicKey(public), input, signature) {
		return false
	}
	verifiedSignatures.Lock()
	if len(verifiedSignatures.keys) >= verifiedLimit {
		clear(verifiedSignatures.keys)
	}
	verifiedSignatures.keys[hash] = struct{}{}
	verifiedSignatures.Unlock()
	return true
}

// SpaceID derives the 160-bit lower-case identifier from the owner's public key.
func SpaceID(owner [32]byte) (string, error) {
	if !ValidSigningKey(owner[:]) {
		return "", ErrInvalid
	}
	raw, err := frame([]byte("tmt-colab-space-id-v1"), owner[:])
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return spaceEncoding.EncodeToString(sum[:20]), nil
}
