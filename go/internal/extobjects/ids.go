package extobjects

import (
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
)

// base64URL is unpadded RFC 4648 base64url refusing padding, other alphabets
// and nonzero unused bits. Go's decoder skips CR and LF, so decodeBase64URL
// refuses them first.
var base64URL = base64.RawURLEncoding.Strict()

func decodeBase64URL(text string, max int) ([]byte, error) {
	if len(text) > base64URL.EncodedLen(max) || strings.ContainsAny(text, "\r\n") {
		return nil, ErrValue
	}
	bytes, err := base64URL.DecodeString(text)
	if err != nil {
		return nil, ErrValue
	}
	return bytes, nil
}

func lowerHex(text string, out []byte) error {
	if len(text) != 2*len(out) {
		return ErrValue
	}
	for i := 0; i < len(text); i++ {
		if c := text[i]; !('0' <= c && c <= '9' || 'a' <= c && c <= 'f') {
			return ErrValue
		}
	}
	_, err := hex.Decode(out, []byte(text))
	if err != nil {
		return ErrValue
	}
	return nil
}

// Uuid4 is a lowercase hyphenated UUID of version 4 and RFC 4122 variant.
type Uuid4 [16]byte

// ParseUuid4 accepts exactly the canonical spelling.
func ParseUuid4(text string) (Uuid4, error) {
	var value Uuid4
	if len(text) != 36 || text[8] != '-' || text[13] != '-' || text[18] != '-' || text[23] != '-' {
		return value, ErrValue
	}
	if text[14] != '4' || !strings.ContainsRune("89ab", rune(text[19])) {
		return value, ErrValue
	}
	err := lowerHex(text[:8]+text[9:13]+text[14:18]+text[19:23]+text[24:], value[:])
	return value, err
}

func (u Uuid4) String() string {
	h := hex.EncodeToString(u[:])
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// Counter is a positive correlation counter spelled as a canonical decimal
// string over the whole uint64 range; it is never a JSON number.
type Counter uint64

// NewCounter refuses zero.
func NewCounter(value uint64) (Counter, error) {
	if value == 0 {
		return 0, ErrValue
	}
	return Counter(value), nil
}

// ParseCounter accepts ^[1-9][0-9]{0,19}$ within uint64.
func ParseCounter(text string) (Counter, error) {
	if text == "" || len(text) > 20 || text[0] == '0' {
		return 0, ErrValue
	}
	for i := 0; i < len(text); i++ {
		if text[i] < '0' || text[i] > '9' {
			return 0, ErrValue
		}
	}
	value, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		return 0, ErrValue
	}
	return NewCounter(value)
}

func (c Counter) String() string { return strconv.FormatUint(uint64(c), 10) }

// Bytes32 is exactly 32 opaque bytes, spelled as 43 characters of unpadded
// base64url.
type Bytes32 [32]byte

// ParseBytes32 accepts exactly the canonical spelling.
func ParseBytes32(text string) (Bytes32, error) {
	var value Bytes32
	bytes, err := decodeBase64URL(text, 33)
	if err != nil || len(bytes) != 32 {
		return value, ErrValue
	}
	copy(value[:], bytes)
	return value, nil
}

func (b Bytes32) String() string { return base64URL.EncodeToString(b[:]) }

// Sha256Hex is a SHA-256 digest spelled as 64 lowercase hexadecimal digits.
type Sha256Hex [32]byte

// ParseSha256Hex accepts exactly the canonical spelling.
func ParseSha256Hex(text string) (Sha256Hex, error) {
	var value Sha256Hex
	err := lowerHex(text, value[:])
	return value, err
}

func (s Sha256Hex) String() string { return hex.EncodeToString(s[:]) }

// Policy is opaque policy input of at most PolicyBytes, spelled as unpadded
// base64url. It carries no meaning here and grants no authority.
type Policy struct{ bytes string }

// NewPolicy refuses input over PolicyBytes.
func NewPolicy(bytes []byte) (Policy, error) {
	if len(bytes) > PolicyBytes {
		return Policy{}, ErrValue
	}
	return Policy{string(bytes)}, nil
}

// ParsePolicy accepts canonical base64url of at most PolicyBytes.
func ParsePolicy(text string) (Policy, error) {
	bytes, err := decodeBase64URL(text, PolicyBytes)
	return Policy{string(bytes)}, err
}

// Bytes returns a copy of the policy input.
func (p Policy) Bytes() []byte  { return []byte(p.bytes) }
func (p Policy) String() string { return base64URL.EncodeToString([]byte(p.bytes)) }

// Chunk is opaque payload bytes of at most ChunkBytes, spelled as unpadded
// base64url. Empty is valid here; a frame that needs a non-empty part says so.
type Chunk struct{ bytes string }

// NewChunk refuses input over ChunkBytes.
func NewChunk(bytes []byte) (Chunk, error) {
	if len(bytes) > ChunkBytes {
		return Chunk{}, ErrValue
	}
	return Chunk{string(bytes)}, nil
}

// ParseChunk accepts canonical base64url of at most ChunkBytes.
func ParseChunk(text string) (Chunk, error) {
	bytes, err := decodeBase64URL(text, ChunkBytes)
	return Chunk{string(bytes)}, err
}

// Bytes returns a copy of the chunk.
func (c Chunk) Bytes() []byte  { return []byte(c.bytes) }
func (c Chunk) Len() int       { return len(c.bytes) }
func (c Chunk) String() string { return base64URL.EncodeToString([]byte(c.bytes)) }
