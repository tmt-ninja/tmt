package remoteprotocol

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const profile = "local-v1"

var pairingEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// Enrollment holds decoded values. A transcript alone grants no authority.
type Enrollment struct {
	MachineID       string
	WindowID        string
	OfferID         string
	ServerChallenge [16]byte
	ClientNonce     [16]byte
	Kind            string
	Origin          string
	Name            string
	PublicKey       [32]byte
}

func (offer Enrollment) CanonicalBytes() ([]byte, error) {
	if !remoteID(offer.MachineID) || !remoteID(offer.WindowID) || !remoteID(offer.OfferID) || !ValidDeviceName(offer.Name) {
		return nil, errInvalidBytes
	}
	switch offer.Kind {
	case "cli":
		if offer.Origin != "cli" {
			return nil, errInvalidBytes
		}
	case "browser":
		if !doorOrigin(offer.Origin) {
			return nil, errInvalidBytes
		}
	case "addon":
		if !addonOrigin(offer.Origin) {
			return nil, errInvalidBytes
		}
	default:
		return nil, errInvalidBytes
	}
	return frame([]byte("tmt-device-pair-v1"), []byte(profile), []byte(offer.MachineID), []byte(offer.WindowID),
		[]byte(offer.OfferID), offer.ServerChallenge[:], offer.ClientNonce[:], []byte(offer.Kind), []byte(offer.Origin),
		[]byte(offer.Name), offer.PublicKey[:])
}

// PossessionBytes frames the message signed by an enrolling device.
func PossessionBytes(enrollment []byte, mac [sha256.Size]byte) ([]byte, error) {
	return frame([]byte("tmt-device-pair-possession-v1"), enrollment, mac[:])
}

// CancellationBytes frames the proof that cancels an automatic offer.
func CancellationBytes(enrollment []byte, mac [sha256.Size]byte) ([]byte, error) {
	return frame([]byte("tmt-device-pair-cancel-v1"), enrollment, mac[:])
}

func remoteID(value string) bool {
	return canonicalID(value) && value[14] == '4' && strings.ContainsRune("89ab", rune(value[19]))
}

// CoreID reports whether value is a canonical lowercase core UUID reference.
func CoreID(value string) bool { return canonicalID(value) }

func canonicalID(value string) bool {
	if len(value) != 36 || value == "00000000-0000-0000-0000-000000000000" {
		return false
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		switch i {
		case 8, 13, 18, 23:
			if ch != '-' {
				return false
			}
		default:
			if !(ch >= '0' && ch <= '9') && !(ch >= 'a' && ch <= 'f') {
				return false
			}
		}
	}
	return true
}

func doorOrigin(value string) bool {
	port, matches := strings.CutPrefix(value, "http://127.0.0.1:")
	if !matches || len(port) == 0 || len(port) > 5 {
		return false
	}
	number, err := strconv.ParseUint(port, 10, 16)
	return err == nil && number != 0 && strconv.FormatUint(number, 10) == port
}

func addonOrigin(value string) bool {
	id, matches := strings.CutPrefix(value, "chrome-extension://")
	return matches && len(id) == 32 && strings.IndexFunc(id, func(ch rune) bool { return ch < 'a' || ch > 'p' }) < 0
}

// ValidDeviceName admits the exact UTF-8 name used for enrollment and rename.
func ValidDeviceName(value string) bool {
	if len(value) == 0 || len(value) > 64 || !utf8.ValidString(value) {
		return false
	}
	nonblank := false
	for _, ch := range value {
		if unicode.IsControl(ch) {
			return false
		}
		nonblank = nonblank || (!unicode.IsSpace(ch) && ch != '\ufeff')
	}
	return nonblank
}

// PairingCodeText renders the uppercase code in four-character groups.
func PairingCodeText(code [16]byte) string {
	symbols := pairingEncoding.EncodeToString(code[:])
	var grouped strings.Builder
	for i := 0; i < len(symbols); i += 4 {
		if i != 0 {
			grouped.WriteByte('-')
		}
		grouped.WriteString(symbols[i:min(i+4, len(symbols))])
	}
	return grouped.String()
}

// ParsePairingCode admits only the canonical 16-byte value after removing ASCII
// spaces and hyphens.
func ParsePairingCode(value string) ([16]byte, error) {
	var symbols [26]byte
	var result [16]byte
	count := 0
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case ' ', '-':
			continue
		}
		if count == len(symbols) {
			return result, errInvalidBytes
		}
		symbols[count] = value[i]
		count++
	}
	if count != len(symbols) {
		return result, errInvalidBytes
	}
	decoded, err := pairingEncoding.DecodeString(string(symbols[:]))
	if err != nil || len(decoded) != len(result) || pairingEncoding.EncodeToString(decoded) != string(symbols[:]) {
		return result, errInvalidBytes
	}
	return [16]byte(decoded), nil
}

// DecodeBinary reads an exact-size RFC 4648 base64url field without padding.
func DecodeBinary(text string, size int) ([]byte, error) {
	encoding := base64.RawURLEncoding.Strict()
	if size < 0 || len(text) != encoding.EncodedLen(size) {
		return nil, errInvalidBytes
	}
	decoded, err := encoding.DecodeString(text)
	if err != nil || len(decoded) != size || encoding.EncodeToString(decoded) != text {
		return nil, errInvalidBytes
	}
	return decoded, nil
}

// NewID returns a random lowercase UUIDv4, the form of every Remote ID.
func NewID() string {
	var id [16]byte
	_, _ = rand.Read(id[:])
	id[6] = id[6]&0x0f | 0x40
	id[8] = id[8]&0x3f | 0x80
	text := hex.EncodeToString(id[:])
	return text[:8] + "-" + text[8:12] + "-" + text[12:16] + "-" + text[16:20] + "-" + text[20:]
}

// ValidDoorOrigin checks the canonical loopback address in live descriptors.
func ValidDoorOrigin(s string) bool { return doorOrigin(s) }

// ValidRemoteID checks the UUIDv4 grammar used by remote machines.
func ValidRemoteID(s string) bool { return remoteID(s) }
