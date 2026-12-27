package colabmodel

import (
	"bytes"
	"crypto/sha256"
	json "encoding/json/v2"
	"strconv"
)

const certificateDomain = "tmt-colab-device-cert-v1"

type Certificate struct {
	Space, IssuerKind, IssuerID, DeviceID, MembershipRevision string
	SigningKey, EncryptionKey                                 [32]byte
	IssuedAt, ExpiresAt                                       uint64
}

func (c Certificate) Encode() ([]byte, error) {
	_, revisionErr := parseDecimal(c.MembershipRevision, false)
	if !ValidSpaceID(c.Space) || !ValidGeneratedID(c.IssuerID) || !ValidGeneratedID(c.DeviceID) ||
		(c.IssuerKind != "member" && c.IssuerKind != "link") || !ValidSigningKey(c.SigningKey[:]) ||
		revisionErr != nil || c.ExpiresAt > MaxTimestamp || c.ExpiresAt <= c.IssuedAt {
		return nil, ErrInvalid
	}
	return frame([]byte(certificateDomain), []byte("1"), []byte(c.Space), []byte(c.IssuerKind),
		[]byte(c.IssuerID), []byte(c.DeviceID), c.SigningKey[:], c.EncryptionKey[:], []byte(c.MembershipRevision),
		strconv.AppendUint(nil, c.IssuedAt, 10), strconv.AppendUint(nil, c.ExpiresAt, 10))
}

func DecodeCertificate(raw []byte) (Certificate, error) {
	f, err := splitFields(raw, 11, 1024)
	if err != nil || string(f[0]) != certificateDomain || string(f[1]) != "1" ||
		len(f[6]) != 32 || len(f[7]) != 32 {
		return Certificate{}, ErrInvalid
	}
	issued, issueErr := parseDecimal(string(f[9]), true)
	expires, expiryErr := parseDecimal(string(f[10]), true)
	if issueErr != nil || expiryErr != nil {
		return Certificate{}, ErrInvalid
	}
	c := Certificate{
		Space: string(f[2]), IssuerKind: string(f[3]), IssuerID: string(f[4]), DeviceID: string(f[5]),
		MembershipRevision: string(f[8]), SigningKey: [32]byte(f[6]), EncryptionKey: [32]byte(f[7]),
		IssuedAt: issued, ExpiresAt: expires,
	}
	if encoded, err := c.Encode(); err != nil || !bytes.Equal(encoded, raw) {
		return Certificate{}, ErrInvalid
	}
	return c, nil
}

type CertificateChain struct {
	issuerStatement [32]byte
	certificate     []byte
	signature       [64]byte
}

// Native emits the chain members in key order.
type certificateWire struct {
	DeviceCertificate string `json:"deviceCertificate"`
	IssuerSignature   string `json:"issuerSignature"`
	IssuerStatement   string `json:"issuerStatement"`
	Version           uint8  `json:"version"`
}

func ParseCertificateChain(input []byte) (*CertificateChain, error) {
	if len(input) > 16*1024 {
		return nil, ErrInvalid
	}
	var w certificateWire
	if err := json.Unmarshal(input, &w, json.RejectUnknownMembers(true)); err != nil || w.Version != 1 {
		return nil, ErrInvalid
	}
	cert, cErr := decodeBinary(w.DeviceCertificate, 1024)
	statement, stErr := decodeBinary(w.IssuerStatement, 32)
	signature, siErr := decodeBinary(w.IssuerSignature, 64)
	if cErr != nil || stErr != nil || siErr != nil || len(statement) != 32 || len(signature) != 64 {
		return nil, ErrInvalid
	}
	if _, err := DecodeCertificate(cert); err != nil {
		return nil, err
	}
	return &CertificateChain{[32]byte(statement), cert, [64]byte(signature)}, nil
}

func (c *CertificateChain) JSON() ([]byte, error) {
	return json.Marshal(certificateWire{binaryEncoding.EncodeToString(c.certificate),
		binaryEncoding.EncodeToString(c.signature[:]), binaryEncoding.EncodeToString(c.issuerStatement[:]), 1})
}

func (c *CertificateChain) Certificate() (Certificate, error) {
	return DecodeCertificate(c.certificate)
}

func (c *CertificateChain) Digest() ([32]byte, error) {
	raw, err := frame([]byte("tmt-colab-chain-v1"), []byte("1"), c.issuerStatement[:], c.certificate, c.signature[:])
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}

// Verify requires an issuer the caller resolved from this exact owner statement.
func (c *CertificateChain) Verify(statement [32]byte, expected Certificate, issuer [32]byte) error {
	cert, err := c.Certificate()
	if err != nil || c.issuerStatement != statement || cert != expected ||
		!VerifySignature(issuer[:], c.certificate, c.signature[:]) {
		return ErrInvalid
	}
	return nil
}
