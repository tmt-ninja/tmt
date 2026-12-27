package pagestore

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
)

// ErrSealed reports a row that this key did not seal for this place.
var ErrSealed = errors.New("a row of the Colab page store is damaged, or was sealed with another key")

// keys seal rows with AES-256-GCM. Each seal takes a fresh random nonce.
type keys struct {
	aead cipher.AEAD
	mac  []byte
}

func newKeys(key [32]byte) (*keys, error) {
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	mac, err := hkdf.Key(sha256.New, key[:], nil, "tmt-colab-page-store-change-v1", 32)
	return &keys{aead, mac}, err
}

// place names one row: its table, its page and every column beside the sealed
// value that a reader relies on. A row moved or relabelled does not open.
func place(parts ...any) []byte {
	raw, err := json.Marshal(append([]any{"tmt-colab-page-store-v1"}, parts...))
	if err != nil {
		panic(err) // only strings and numbers are passed
	}
	return raw
}

func (k *keys) seal(plain []byte, at ...any) []byte {
	return k.aead.Seal(nil, nil, plain, place(at...))
}

func (k *keys) open(raw []byte, at ...any) ([]byte, error) {
	plain, err := k.aead.Open(nil, nil, raw, place(at...))
	if err != nil {
		return nil, ErrSealed
	}
	return plain, nil
}

func (k *keys) hash(plain []byte) []byte {
	h := hmac.New(sha256.New, k.mac)
	h.Write(plain)
	return h.Sum(nil)
}

// sealWho seals who it was for its row, or stores none when nobody knows.
func (k *keys) sealWho(w pagerecord.Who, at ...any) any {
	if w == (pagerecord.Who{}) {
		return nil
	}
	raw, err := json.Marshal(w)
	if err != nil {
		panic(err) // strings and a bool
	}
	return k.seal(raw, append([]any{"who"}, at...)...)
}

func (k *keys) openWho(raw []byte, at ...any) (w pagerecord.Who, err error) {
	if raw == nil {
		return w, nil
	}
	if raw, err = k.open(raw, append([]any{"who"}, at...)...); err == nil {
		err = json.Unmarshal(raw, &w)
	}
	return w, err
}
