// Package remoteprotocol implements the canonical bytes of remote-channel-v1.
package remoteprotocol

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"math"
)

var errInvalidBytes = errors.New("invalid local-v1 bytes")

// frame encodes fields as unsigned big-endian lengths followed by their bytes.
func frame(fields ...[]byte) ([]byte, error) {
	size := 0
	for _, field := range fields {
		if uint64(len(field)) > math.MaxUint32 || len(field) > math.MaxInt-size-4 {
			return nil, errInvalidBytes
		}
		size += 4 + len(field)
	}
	out := make([]byte, 0, size)
	for _, field := range fields {
		out = binary.BigEndian.AppendUint32(out, uint32(len(field)))
		out = append(out, field...)
	}
	return out, nil
}

// Frame is the shared length-prefixed field framing of local-v1.
func Frame(fields ...[]byte) ([]byte, error) { return frame(fields...) }

func mac(key, message []byte) [sha256.Size]byte {
	hash := hmac.New(sha256.New, key)
	_, _ = hash.Write(message)
	return [sha256.Size]byte(hash.Sum(nil))
}

// EnrollmentMAC signs the canonical enrollment transcript with the pairing code.
func EnrollmentMAC(code [16]byte, enrollment []byte) [sha256.Size]byte {
	return mac(code[:], enrollment)
}

// ResponseKey derives the key for the receipt proof from the same enrollment.
func ResponseKey(code [16]byte, enrollment []byte) ([sha256.Size]byte, error) {
	input, err := frame([]byte("tmt-device-pair-response-key-v1"), enrollment)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return mac(code[:], input), nil
}

// ServerProof authenticates the exact receipt bytes before decoding its JSON.
func ServerProof(key [sha256.Size]byte, receipt []byte) ([sha256.Size]byte, error) {
	input, err := frame([]byte("tmt-device-pair-response-v1"), receipt)
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	return mac(key[:], input), nil
}

// VerifyServerProof requires a full-length constant-time MAC comparison.
func VerifyServerProof(key [sha256.Size]byte, receipt, proof []byte) bool {
	want, err := ServerProof(key, receipt)
	return err == nil && hmac.Equal(want[:], proof)
}
