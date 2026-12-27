package colabmodel

import (
	"crypto/ecdh"
	"crypto/ed25519"
)

func SigningPublicKey(seed [32]byte) [32]byte {
	private := ed25519.NewKeyFromSeed(seed[:])
	defer clear(private)
	return [32]byte(private[32:])
}

func EncryptionPublicKey(seed [32]byte) ([32]byte, error) {
	private, err := ecdh.X25519().NewPrivateKey(seed[:])
	if err != nil {
		return [32]byte{}, ErrInvalid
	}
	return [32]byte(private.PublicKey().Bytes()), nil
}
