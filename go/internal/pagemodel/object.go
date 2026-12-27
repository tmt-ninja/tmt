package colabmodel

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	json "encoding/json/v2"
)

const (
	objectDomain     = "tmt-colab-object-v1"
	ObjectSuite      = "aes256gcm-hkdfsha256-ed25519-v1"
	maxObjectHeader  = 1024
	MaxPlaintext     = 16 * 1024 * 1024
	MaxEnvelopeJSON  = (MaxPlaintext+2048)*4/3 + 2048
	MaxEnvelopeBytes = MaxPlaintext + 2048
	objectMagic      = "TCOB"
	objectVersion    = 2
	objectTagSize    = 16
)

var objectNonce [12]byte

// ObjectContext identifies the exact object the caller has admitted.
type ObjectContext struct {
	Space, Page, Epoch, Kind, Namespace string
	AuthorDevice, MembershipRevision    string
	StreamSeq                           string
	PrevHash                            [32]byte
}

type ObjectHeader struct {
	Context       ObjectContext
	ObjectID      string
	CoveredDevice *string
}

func (h ObjectHeader) Encode() ([]byte, error) {
	c := h.Context
	_, epochErr := parseDecimal(c.Epoch, false)
	_, revisionErr := parseDecimal(c.MembershipRevision, false)
	seq, seqErr := parseDecimal(c.StreamSeq, true)
	if !ValidSpaceID(c.Space) || !ValidGeneratedID(c.Page) || !ValidGeneratedID(c.AuthorDevice) ||
		!ValidObjectID(h.ObjectID) || !validNamespace(c.Namespace) ||
		epochErr != nil || revisionErr != nil || seqErr != nil ||
		(c.Kind == "fold") != (h.CoveredDevice != nil) {
		return nil, ErrInvalid
	}
	zeroPrevious := c.PrevHash == [32]byte{}
	switch c.Kind {
	case "update", "checkpoint", "fold":
		if seq == 0 || c.Kind == "update" && seq == 1 && !zeroPrevious {
			return nil, ErrInvalid
		}
	case "html", "asset":
		if seq != 0 || !zeroPrevious || c.Kind == "html" && c.Namespace != "content" {
			return nil, ErrInvalid
		}
	default:
		return nil, ErrInvalid
	}
	fields := [][]byte{[]byte(objectDomain), []byte("1"), []byte(ObjectSuite),
		[]byte(c.Space), []byte(c.Page), []byte(c.Epoch), []byte(c.Kind), []byte(c.Namespace),
		[]byte(h.ObjectID), []byte(c.AuthorDevice), []byte(c.MembershipRevision),
		[]byte(c.StreamSeq), c.PrevHash[:]}
	if h.CoveredDevice != nil {
		if !ValidGeneratedID(*h.CoveredDevice) {
			return nil, ErrInvalid
		}
		fields = append(fields, []byte(*h.CoveredDevice))
	}
	return frame(fields...)
}

func DecodeObjectHeader(raw []byte) (ObjectHeader, error) {
	fields, err := splitFields(raw, 14, maxObjectHeader)
	if err != nil {
		fields, err = splitFields(raw, 13, maxObjectHeader)
	}
	if err != nil || string(fields[0]) != objectDomain || string(fields[1]) != "1" ||
		string(fields[2]) != ObjectSuite || len(fields[12]) != 32 {
		return ObjectHeader{}, ErrInvalid
	}
	h := ObjectHeader{
		Context: ObjectContext{
			Space: string(fields[3]), Page: string(fields[4]), Epoch: string(fields[5]),
			Kind: string(fields[6]), Namespace: string(fields[7]), AuthorDevice: string(fields[9]),
			MembershipRevision: string(fields[10]), StreamSeq: string(fields[11]), PrevHash: [32]byte(fields[12]),
		},
		ObjectID: string(fields[8]),
	}
	if len(fields) == 14 {
		covered := string(fields[13])
		h.CoveredDevice = &covered
	}
	if encoded, err := h.Encode(); err != nil || !bytes.Equal(encoded, raw) {
		return ObjectHeader{}, ErrInvalid
	}
	return h, nil
}

// ObjectEnvelope holds an immutable Colab object. Parsing it checks syntax only.
type ObjectEnvelope struct {
	header, ciphertext []byte
	signature          [64]byte
}

// Signature returns a copy of the envelope signature for its asset descriptor.
func (e *ObjectEnvelope) Signature() [64]byte { return e.signature }

type objectWire struct {
	Header     string `json:"header"`
	Nonce      string `json:"nonce"`
	Ciphertext string `json:"ciphertext"`
	Signature  string `json:"signature"`
}

func ParseObjectJSON(raw []byte) (*ObjectEnvelope, error) {
	if len(raw) > MaxEnvelopeJSON {
		return nil, ErrInvalid
	}
	var w objectWire
	if err := json.Unmarshal(raw, &w, json.RejectUnknownMembers(true)); err != nil {
		return nil, ErrInvalid
	}
	header, err := decodeBinary(w.Header, maxObjectHeader)
	if err != nil {
		return nil, err
	}
	decoded, err := DecodeObjectHeader(header)
	if err != nil {
		return nil, err
	}
	nonce, err := decodeBinary(w.Nonce, len(objectNonce))
	if err != nil || !bytes.Equal(nonce, objectNonce[:]) {
		return nil, ErrInvalid
	}
	ciphertext, err := decodeBinary(w.Ciphertext, plaintextLimit(decoded.Context.Kind)+objectTagSize)
	if err != nil || len(ciphertext) < objectTagSize {
		return nil, ErrInvalid
	}
	signature, err := decodeBinary(w.Signature, 64)
	if err != nil || len(signature) != 64 {
		return nil, ErrInvalid
	}
	return &ObjectEnvelope{header, ciphertext, [64]byte(signature)}, nil
}

func (e *ObjectEnvelope) JSONV1() ([]byte, error) {
	return json.Marshal(objectWire{
		Header: binaryEncoding.EncodeToString(e.header), Nonce: binaryEncoding.EncodeToString(objectNonce[:]),
		Ciphertext: binaryEncoding.EncodeToString(e.ciphertext), Signature: binaryEncoding.EncodeToString(e.signature[:]),
	})
}

func ParseObjectBytes(raw []byte) (*ObjectEnvelope, error) {
	if len(raw) < 7 || len(raw) > MaxEnvelopeBytes || string(raw[:4]) != objectMagic || raw[4] != objectVersion {
		return nil, ErrInvalid
	}
	length := int(binary.BigEndian.Uint16(raw[5:7]))
	if length < 1 || length > maxObjectHeader || len(raw) < 7+length+64+objectTagSize {
		return nil, ErrInvalid
	}
	header := raw[7 : 7+length]
	signature := raw[7+length : 7+length+64]
	ciphertext := raw[7+length+64:]
	decoded, err := DecodeObjectHeader(header)
	if err != nil || len(ciphertext) > plaintextLimit(decoded.Context.Kind)+objectTagSize {
		return nil, ErrInvalid
	}
	return &ObjectEnvelope{bytes.Clone(header), bytes.Clone(ciphertext), [64]byte(signature)}, nil
}

func (e *ObjectEnvelope) Bytes() []byte {
	out := make([]byte, 0, 7+len(e.header)+len(e.signature)+len(e.ciphertext))
	out = append(out, objectMagic...)
	out = append(out, objectVersion)
	out = binary.BigEndian.AppendUint16(out, uint16(len(e.header)))
	out = append(out, e.header...)
	out = append(out, e.signature[:]...)
	return append(out, e.ciphertext...)
}

func (e *ObjectEnvelope) Header() (ObjectHeader, error) {
	return DecodeObjectHeader(e.header)
}

func (e *ObjectEnvelope) signatureInput() ([]byte, error) {
	hash := sha256.Sum256(e.ciphertext)
	return frame([]byte("tmt-colab-signature-v1"), e.header, objectNonce[:], hash[:])
}

// VerifyAuthor checks the encrypted object without opening its plaintext.
func (e *ObjectEnvelope) VerifyAuthor(key [32]byte) bool {
	input, err := e.signatureInput()
	return err == nil && VerifySignature(key[:], input, e.signature[:])
}

func (e *ObjectEnvelope) Hash() ([32]byte, error) {
	raw, err := frame([]byte("tmt-colab-envelope-hash-v1"), e.header, objectNonce[:], e.ciphertext, e.signature[:])
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}

func plaintextLimit(kind string) int {
	if kind == "update" {
		return 256 * 1024
	}
	return MaxPlaintext
}
