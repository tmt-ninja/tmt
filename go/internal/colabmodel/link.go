package colabmodel

import (
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// LinkKeys keeps a link's capabilities separate from the transport's device key.
type LinkKeys struct {
	space, id             string
	signer                ed25519.PrivateKey
	recipient             RecipientKey
	joinProof, rulesToken [32]byte
}

func deriveLinkLabel(seed [32]byte, label, space, id string) ([32]byte, error) {
	info, err := frame([]byte(label), []byte(space), []byte(id))
	if err != nil {
		return [32]byte{}, err
	}
	key, err := hkdf.Key(sha256.New, seed[:], nil, string(info), 32)
	if err != nil {
		return [32]byte{}, err
	}
	defer clear(key)
	return [32]byte(key), nil
}

func DeriveLinkKeys(seed [32]byte, space, id string) (*LinkKeys, error) {
	if !ValidSpaceID(space) || !ValidGeneratedID(id) {
		return nil, ErrInvalid
	}
	sign, err := deriveLinkLabel(seed, "tmt-colab-link-signing-seed-v1", space, id)
	if err != nil {
		return nil, err
	}
	defer clear(sign[:])
	encrypt, err := deriveLinkLabel(seed, "tmt-colab-link-encryption-seed-v1", space, id)
	if err != nil {
		return nil, err
	}
	defer clear(encrypt[:])
	recipient, err := NewRecipientKey(encrypt)
	if err != nil {
		return nil, err
	}
	rules, err := deriveLinkLabel(seed, "tmt-colab-link-rules-token-v1", space, id)
	if err != nil {
		return nil, err
	}
	msg, err := frame([]byte("tmt-colab-join-v1"), []byte(space), []byte(id))
	if err != nil {
		return nil, err
	}
	mac := hmac.New(sha256.New, seed[:])
	mac.Write(msg)
	return &LinkKeys{space: space, id: id, signer: ed25519.NewKeyFromSeed(sign[:]),
		recipient: recipient, joinProof: [32]byte(mac.Sum(nil)), rulesToken: rules}, nil
}

func (k *LinkKeys) SigningPublic() [32]byte { return [32]byte(k.signer[32:]) }
func (k *LinkKeys) Recipient() RecipientKey { return k.recipient }
func (k *LinkKeys) JoinProof() [32]byte     { return k.joinProof }
func (k *LinkKeys) RulesToken() string      { return binaryEncoding.EncodeToString(k.rulesToken[:]) }

func (k *LinkKeys) Certify(cert Certificate) ([64]byte, error) {
	if cert.Space != k.space || cert.IssuerID != k.id || cert.IssuerKind != "link" {
		return [64]byte{}, ErrInvalid
	}
	input, err := cert.Encode()
	if err != nil {
		return [64]byte{}, err
	}
	return [64]byte(ed25519.Sign(k.signer, input)), nil
}

type LinkTransport uint8

const (
	LinkDoor LinkTransport = iota + 1
	LinkHosted
)

// LinkDevice derives a stable UUID and signing seed for one link transport.
func LinkDevice(seed [32]byte, space, id string, transport LinkTransport) (string, [32]byte, error) {
	var signingLabel, idLabel string
	switch transport {
	case LinkDoor:
		signingLabel, idLabel = "tmt-colab-link-device-seed-v1", "tmt-colab-link-device-id-v1"
	case LinkHosted:
		signingLabel, idLabel = "tmt-colab-link-hosted-device-seed-v1", "tmt-colab-link-hosted-device-id-v1"
	default:
		return "", [32]byte{}, ErrInvalid
	}
	name, err := deriveLinkLabel(seed, idLabel, space, id)
	if err != nil {
		return "", [32]byte{}, err
	}
	defer clear(name[:])
	name[6] = name[6]&15 | 64
	name[8] = name[8]&63 | 128
	encoded := hex.EncodeToString(name[:16])
	deviceID := encoded[:8] + "-" + encoded[8:12] + "-" + encoded[12:16] + "-" + encoded[16:20] + "-" + encoded[20:]
	sign, err := deriveLinkLabel(seed, signingLabel, space, id)
	return deviceID, sign, err
}

func LinkDeviceChain(seed [32]byte, space, id, revision string, statement [32]byte, transport LinkTransport) (*CertificateChain, error) {
	link, err := DeriveLinkKeys(seed, space, id)
	if err != nil {
		return nil, err
	}
	defer clear(link.signer)
	device, sign, err := LinkDevice(seed, space, id, transport)
	if err != nil {
		return nil, err
	}
	defer clear(sign[:])
	signer := ed25519.NewKeyFromSeed(sign[:])
	defer clear(signer)
	cert := Certificate{Space: space, IssuerKind: "link", IssuerID: id, DeviceID: device, MembershipRevision: revision,
		SigningKey: [32]byte(signer[32:]), EncryptionKey: link.Recipient().PublicKey(), ExpiresAt: MaxTimestamp}
	raw, err := cert.Encode()
	if err != nil {
		return nil, err
	}
	sig, err := link.Certify(cert)
	if err != nil {
		return nil, err
	}
	return &CertificateChain{statement, raw, sig}, nil
}

// ReaderSessionInput is what a link reader signs to turn a challenge into a
// session ticket.
func ReaderSessionInput(id string, nonce [32]byte, space, page, epoch string, chain [32]byte, expires uint64) ([]byte, error) {
	return frame([]byte("tmt-colab-reader-session-v1"), []byte("1"), []byte(id), nonce[:], []byte(space), []byte(page), []byte(epoch), chain[:], []byte(strconv.FormatUint(expires, 10)))
}
