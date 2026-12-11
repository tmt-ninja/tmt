package remoteprotocol

import (
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"strings"
)

// The canonical asset is pinned by the Rust and browser Remote implementations.
// Keep the Go bytes identical when refreshing the embedded assets.
//
//go:generate cp ../../../extensions/tmt-remote/rust/tmt-remote/assets/bip39-english.txt bip39-english.txt
//go:embed bip39-english.txt
var fingerprintList string

var fingerprintWords = strings.Split(strings.TrimSuffix(fingerprintList, "\n"), "\n")

// FingerprintIndexes reads four 11-bit values from the leading 44 SHA-256 bits.
func FingerprintIndexes(key [32]byte) [4]uint16 {
	// Both input lengths are compile-time fixed and fit the framing bound.
	message, _ := frame([]byte("tmt-local-key-fingerprint-v1"), key[:])
	hash := sha256.Sum256(message)
	head := binary.BigEndian.Uint64(hash[:8])
	return [4]uint16{uint16(head >> 53), uint16(head>>42) & 0x7ff, uint16(head>>31) & 0x7ff, uint16(head>>20) & 0x7ff}
}

// FingerprintWords renders the owner-visible comparison words.
func FingerprintWords(key [32]byte) ([4]string, error) {
	var result [4]string
	if len(fingerprintWords) != 2048 {
		return result, errInvalidBytes
	}
	for i, index := range FingerprintIndexes(key) {
		result[i] = fingerprintWords[index]
	}
	return result, nil
}
