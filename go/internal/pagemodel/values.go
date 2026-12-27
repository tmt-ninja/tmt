// Package colabmodel implements Colab's authenticated wire formats.
// Callers establish membership and stream authority before opening objects.
package colabmodel

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
)

var ErrInvalid = errors.New("invalid Colab value")

const MaxTimestamp = 1<<53 - 1

var binaryEncoding = base64.RawURLEncoding.Strict()

func ValidSpaceID(value string) bool {
	if len(value) != 32 {
		return false
	}
	for i := range len(value) {
		b := value[i]
		if !(b >= 'a' && b <= 'z' || b >= '2' && b <= '7') {
			return false
		}
	}
	return true
}

func ValidCoreID(value string) bool {
	if len(value) != 36 || value == "00000000-0000-0000-0000-000000000000" {
		return false
	}
	for i := range len(value) {
		switch i {
		case 8, 13, 18, 23:
			if value[i] != '-' {
				return false
			}
		default:
			if !lowerHex(value[i]) {
				return false
			}
		}
	}
	return true
}

// NewGeneratedID makes a random version 4 UUID.
func NewGeneratedID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	h := hex.EncodeToString(b[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func ValidGeneratedID(value string) bool {
	if !ValidCoreID(value) || value[14] != '4' {
		return false
	}
	switch value[19] {
	case '8', '9', 'a', 'b':
		return true
	default:
		return false
	}
}

func ValidObjectID(value string) bool {
	if len(value) != 64 {
		return false
	}
	for i := range len(value) {
		if !lowerHex(value[i]) {
			return false
		}
	}
	return true
}

func lowerHex(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'f'
}

func parseDecimal(value string, allowZero bool) (uint64, error) {
	if len(value) == 0 || len(value) > 20 {
		return 0, ErrInvalid
	}
	n, err := strconv.ParseUint(value, 10, 64)
	if err != nil || strconv.FormatUint(n, 10) != value || n == 0 && !allowZero {
		return 0, ErrInvalid
	}
	return n, nil
}

func validNamespace(value string) bool {
	return value == "content" || value == "own"
}

func decodeBinary(value string, max int) ([]byte, error) {
	if binaryEncoding.DecodedLen(len(value)) > max {
		return nil, ErrInvalid
	}
	raw, err := binaryEncoding.DecodeString(value)
	// DecodeString also accepts line breaks. The wire format has one spelling.
	if err != nil || binaryEncoding.EncodeToString(raw) != value {
		return nil, ErrInvalid
	}
	return raw, nil
}

// Decimal reads a canonical decimal string; zero only when allowZero.
func Decimal(value string, allowZero bool) (uint64, bool) {
	n, err := parseDecimal(value, allowZero)
	return n, err == nil
}

// Binary decodes canonical unpadded URL-safe base64 of at most max bytes.
func Binary(value string, max int) ([]byte, bool) {
	raw, err := decodeBinary(value, max)
	return raw, err == nil && len(raw) <= max
}
