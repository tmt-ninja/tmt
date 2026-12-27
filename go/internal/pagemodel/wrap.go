package colabmodel

import (
	"bytes"
	"crypto/ecdh"
	"crypto/ed25519"
	"crypto/hpke"
	"crypto/sha256"
	json "encoding/json/v2"
)

const wrapDomain = "tmt-colab-wrap-v1"
const wrapSuite = "base-x25519-hkdfsha256-aes256gcm"

var wrapKEM = hpke.DHKEM(ecdh.X25519())

type WrapHeader struct {
	Space, Page, Epoch, RecipientKind, RecipientID, MembershipRevision string
	RecipientKey, SignerKey                                            [32]byte
}

func (h WrapHeader) Encode() ([]byte, error) {
	_, epochErr := parseDecimal(h.Epoch, false)
	_, revisionErr := parseDecimal(h.MembershipRevision, false)
	if !ValidSpaceID(h.Space) || !ValidGeneratedID(h.Page) || !ValidGeneratedID(h.RecipientID) ||
		epochErr != nil || revisionErr != nil || !ValidSigningKey(h.SignerKey[:]) {
		return nil, ErrInvalid
	}
	switch h.RecipientKind {
	case "member", "device", "link", "bridge":
	default:
		return nil, ErrInvalid
	}
	return frame([]byte(wrapDomain), []byte("1"), []byte(wrapSuite), []byte(h.Space), []byte(h.Page),
		[]byte(h.Epoch), []byte(h.RecipientKind), []byte(h.RecipientID),
		h.RecipientKey[:], h.SignerKey[:], []byte(h.MembershipRevision), []byte("epoch-key"))
}

func DecodeWrapHeader(raw []byte) (WrapHeader, error) {
	f, err := splitFields(raw, 12, 1024)
	if err != nil || string(f[0]) != wrapDomain || string(f[1]) != "1" || string(f[2]) != wrapSuite ||
		len(f[8]) != 32 || len(f[9]) != 32 || string(f[11]) != "epoch-key" {
		return WrapHeader{}, ErrInvalid
	}
	h := WrapHeader{Space: string(f[3]), Page: string(f[4]), Epoch: string(f[5]),
		RecipientKind: string(f[6]), RecipientID: string(f[7]), MembershipRevision: string(f[10]),
		RecipientKey: [32]byte(f[8]), SignerKey: [32]byte(f[9])}
	if encoded, err := h.Encode(); err != nil || !bytes.Equal(encoded, raw) {
		return WrapHeader{}, ErrInvalid
	}
	return h, nil
}

type RecipientKey struct{ key hpke.PrivateKey }

func NewRecipientKey(seed [32]byte) (RecipientKey, error) {
	k, err := wrapKEM.NewPrivateKey(seed[:])
	if err != nil {
		return RecipientKey{}, ErrInvalid
	}
	return RecipientKey{key: k}, nil
}

func (r RecipientKey) PublicKey() [32]byte {
	return [32]byte(r.key.PublicKey().Bytes())
}

type WrapEnvelope struct {
	header     []byte
	enc        [32]byte
	ciphertext [48]byte
	signature  [64]byte
}

type wrapWire struct {
	Header     string `json:"header"`
	Enc        string `json:"enc"`
	Ciphertext string `json:"ciphertext"`
	Signature  string `json:"signature"`
}

func ParseWrapJSON(input []byte) (*WrapEnvelope, error) {
	if len(input) > 2048 {
		return nil, ErrInvalid
	}
	return decodeWrapJSON(input)
}

func decodeWrapJSON(input []byte) (*WrapEnvelope, error) {
	var wire wrapWire
	if err := json.Unmarshal(input, &wire, json.RejectUnknownMembers(true)); err != nil {
		return nil, ErrInvalid
	}
	header, hErr := decodeBinary(wire.Header, 1024)
	enc, eErr := decodeBinary(wire.Enc, 32)
	ciphertext, cErr := decodeBinary(wire.Ciphertext, 48)
	signature, sErr := decodeBinary(wire.Signature, 64)
	if hErr != nil || eErr != nil || cErr != nil || sErr != nil ||
		len(enc) != 32 || len(ciphertext) != 48 || len(signature) != 64 {
		return nil, ErrInvalid
	}
	if _, err := DecodeWrapHeader(header); err != nil {
		return nil, err
	}
	return &WrapEnvelope{header, [32]byte(enc), [48]byte(ciphertext), [64]byte(signature)}, nil
}

func (w *WrapEnvelope) JSON() ([]byte, error) {
	return json.Marshal(wrapWire{
		binaryEncoding.EncodeToString(w.header), binaryEncoding.EncodeToString(w.enc[:]),
		binaryEncoding.EncodeToString(w.ciphertext[:]), binaryEncoding.EncodeToString(w.signature[:]),
	})
}

func (w *WrapEnvelope) Header() (WrapHeader, error) { return DecodeWrapHeader(w.header) }

func (w *WrapEnvelope) signatureInput() ([]byte, error) {
	sum := sha256.Sum256(w.ciphertext[:])
	return frame([]byte("tmt-colab-wrap-signature-v1"), []byte("1"), w.header, w.enc[:], sum[:])
}

func (w *WrapEnvelope) VerifyOwner(owner [32]byte) error {
	h, err := w.Header()
	if err != nil || h.SignerKey != owner {
		return ErrInvalid
	}
	if space, err := SpaceID(owner); err != nil || h.Space != space {
		return ErrInvalid
	}
	input, err := w.signatureInput()
	if err != nil || !VerifySignature(owner[:], input, w.signature[:]) {
		return ErrInvalid
	}
	return nil
}

// SealWrap generates a fresh HPKE encapsulation after verifying the owner's header.
func SealWrap(header WrapHeader, epochKey, ownerSeed [32]byte) (*WrapEnvelope, error) {
	signer := ed25519.NewKeyFromSeed(ownerSeed[:])
	defer clear(signer)
	if !bytes.Equal(header.SignerKey[:], signer[32:]) {
		return nil, ErrInvalid
	}
	if space, err := SpaceID(header.SignerKey); err != nil || header.Space != space {
		return nil, ErrInvalid
	}
	raw, err := header.Encode()
	if err != nil {
		return nil, err
	}
	info, err := frame([]byte("tmt-colab-hpke-info-v1"), raw)
	if err != nil {
		return nil, err
	}
	recipient, err := wrapKEM.NewPublicKey(header.RecipientKey[:])
	if err != nil {
		return nil, ErrInvalid
	}
	enc, sender, err := hpke.NewSender(recipient, hpke.HKDFSHA256(), hpke.AES256GCM(), info)
	if err != nil {
		return nil, ErrInvalid
	}
	ciphertext, err := sender.Seal(raw, epochKey[:])
	if err != nil {
		return nil, ErrInvalid
	}
	w := &WrapEnvelope{header: raw, enc: [32]byte(enc), ciphertext: [48]byte(ciphertext)}
	input, err := w.signatureInput()
	if err != nil {
		return nil, err
	}
	w.signature = [64]byte(ed25519.Sign(signer, input))
	return w, nil
}

// Open verifies the caller-admitted header and authenticates the owner before DH.
func (w *WrapEnvelope) Open(expected WrapHeader, recipient RecipientKey, owner [32]byte) ([32]byte, error) {
	h, err := w.Header()
	if err != nil || h != expected || expected.SignerKey != owner ||
		recipient.key == nil || expected.RecipientKey != recipient.PublicKey() {
		return [32]byte{}, ErrInvalid
	}
	if err := w.VerifyOwner(owner); err != nil {
		return [32]byte{}, err
	}
	info, err := frame([]byte("tmt-colab-hpke-info-v1"), w.header)
	if err != nil {
		return [32]byte{}, err
	}
	receiver, err := hpke.NewRecipient(w.enc[:], recipient.key, hpke.HKDFSHA256(), hpke.AES256GCM(), info)
	if err != nil {
		return [32]byte{}, ErrInvalid
	}
	plain, err := receiver.Open(w.header, w.ciphertext[:])
	if err != nil || len(plain) != 32 {
		return [32]byte{}, ErrInvalid
	}
	defer clear(plain)
	return [32]byte(plain), nil
}
