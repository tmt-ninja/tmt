package colabmodel

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
)

const signInDomain = "tmt-colab-signin-v1"

type SignIn struct {
	CodeID, Space, Device     string
	SigningKey, EncryptionKey [32]byte
	Nonce                     [16]byte
}

func (s SignIn) Encode() ([]byte, error) {
	if !ValidGeneratedID(s.CodeID) || !ValidSpaceID(s.Space) || !ValidGeneratedID(s.Device) ||
		!ValidSigningKey(s.SigningKey[:]) {
		return nil, ErrInvalid
	}
	return frame([]byte(signInDomain), []byte("1"), []byte(s.CodeID), []byte(s.Space),
		[]byte(s.Device), s.SigningKey[:], s.EncryptionKey[:], s.Nonce[:])
}

func DecodeSignIn(input []byte) (SignIn, error) {
	f, err := splitFields(input, 8, 1024)
	if err != nil || string(f[0]) != signInDomain || string(f[1]) != "1" ||
		len(f[5]) != 32 || len(f[6]) != 32 || len(f[7]) != 16 {
		return SignIn{}, ErrInvalid
	}
	s := SignIn{CodeID: string(f[2]), Space: string(f[3]), Device: string(f[4]),
		SigningKey: [32]byte(f[5]), EncryptionKey: [32]byte(f[6]), Nonce: [16]byte(f[7])}
	if encoded, err := s.Encode(); err != nil || !bytes.Equal(encoded, input) {
		return SignIn{}, ErrInvalid
	}
	return s, nil
}

func (s SignIn) Proof(code [16]byte) ([32]byte, error) {
	input, err := s.Encode()
	if err != nil {
		return [32]byte{}, err
	}
	mac := hmac.New(sha256.New, code[:])
	mac.Write(input)
	return [32]byte(mac.Sum(nil)), nil
}

func (s SignIn) PossessionInput() ([]byte, error) {
	input, err := s.Encode()
	if err != nil {
		return nil, err
	}
	return frame([]byte("tmt-colab-signin-possession-v1"), []byte("1"), input)
}

func (s SignIn) Verify(code [16]byte, proof, signature []byte) error {
	expected, err := s.Proof(code)
	if err != nil || !hmac.Equal(expected[:], proof) {
		return ErrInvalid
	}
	input, err := s.PossessionInput()
	if err != nil || !VerifySignature(s.SigningKey[:], input, signature) {
		return ErrInvalid
	}
	return nil
}
