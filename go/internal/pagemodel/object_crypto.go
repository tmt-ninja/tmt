package colabmodel

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
)

func deriveObjectKey(secret [32]byte, header []byte) ([]byte, error) {
	info, err := frame([]byte("tmt-colab-object-key-v1"), header)
	if err != nil {
		return nil, err
	}
	return hkdf.Key(sha256.New, secret[:], nil, string(info), 32)
}

func objectCipher(secret [32]byte, header []byte) (cipher.AEAD, error) {
	key, err := deriveObjectKey(secret, header)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// SealObject takes a fresh ID from the OS on each call. A retry keeps the
// resulting envelope. The caller owns the epoch's object-count budget.
func SealObject(context ObjectContext, secret, signingSeed [32]byte, plaintext []byte) (*ObjectEnvelope, error) {
	return sealObject(context, nil, secret, signingSeed, plaintext)
}

func SealFold(context ObjectContext, covered string, secret, signingSeed [32]byte, plaintext []byte) (*ObjectEnvelope, error) {
	return sealObject(context, &covered, secret, signingSeed, plaintext)
}

func sealObject(context ObjectContext, covered *string, secret, signingSeed [32]byte, plaintext []byte) (*ObjectEnvelope, error) {
	if len(plaintext) > plaintextLimit(context.Kind) {
		return nil, ErrInvalid
	}
	var id [32]byte
	if _, err := rand.Read(id[:]); err != nil {
		return nil, err
	}
	header := ObjectHeader{Context: context, CoveredDevice: covered, ObjectID: hex.EncodeToString(id[:])}
	raw, err := header.Encode()
	if err != nil {
		return nil, err
	}
	aead, err := objectCipher(secret, raw)
	if err != nil {
		return nil, err
	}
	e := &ObjectEnvelope{header: raw, ciphertext: aead.Seal(nil, objectNonce[:], plaintext, raw)}
	input, err := e.signatureInput()
	if err != nil {
		return nil, err
	}
	key := ed25519.NewKeyFromSeed(signingSeed[:])
	defer clear(key)
	e.signature = [64]byte(ed25519.Sign(key, input))
	return e, nil
}

// OpenObject verifies and decrypts exactly the context admitted by the caller.
func (e *ObjectEnvelope) OpenObject(expected ObjectContext, secret, authorKey [32]byte) ([]byte, error) {
	h, err := e.Header()
	if err != nil || h.CoveredDevice != nil {
		return nil, ErrInvalid
	}
	return e.openObject(h, expected, secret, authorKey)
}

func (e *ObjectEnvelope) OpenFold(expected ObjectContext, covered string, secret, signerKey [32]byte) ([]byte, error) {
	h, err := e.Header()
	if err != nil || expected.Kind != "fold" || h.CoveredDevice == nil || *h.CoveredDevice != covered {
		return nil, ErrInvalid
	}
	return e.openObject(h, expected, secret, signerKey)
}

func (e *ObjectEnvelope) openObject(h ObjectHeader, expected ObjectContext, secret, signerKey [32]byte) ([]byte, error) {
	length := len(e.ciphertext) - objectTagSize
	if h.Context != expected || length < 0 || length > plaintextLimit(expected.Kind) {
		return nil, ErrInvalid
	}
	input, err := e.signatureInput()
	if err != nil || !VerifySignature(signerKey[:], input, e.signature[:]) {
		return nil, ErrInvalid
	}
	aead, err := objectCipher(secret, e.header)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, objectNonce[:], e.ciphertext, e.header)
	if err != nil {
		return nil, ErrInvalid
	}
	return plain, nil
}

// CheckFoldAnchor proves that the covered writer signed the fold's named update.
func CheckFoldAnchor(fold ObjectHeader, anchor *ObjectEnvelope, coveredKey [32]byte) error {
	if fold.CoveredDevice == nil || fold.Context.Kind != "fold" {
		return ErrInvalid
	}
	h, err := anchor.Header()
	if err != nil {
		return ErrInvalid
	}
	f, a := fold.Context, h.Context
	if a.Kind != "update" || a.AuthorDevice != *fold.CoveredDevice ||
		a.Space != f.Space || a.Page != f.Page || a.Epoch != f.Epoch || a.StreamSeq != f.StreamSeq {
		return ErrInvalid
	}
	hash, err := anchor.Hash()
	if err != nil || hash != f.PrevHash {
		return ErrInvalid
	}
	input, err := anchor.signatureInput()
	if err != nil || !VerifySignature(coveredKey[:], input, anchor.signature[:]) {
		return ErrInvalid
	}
	return nil
}
