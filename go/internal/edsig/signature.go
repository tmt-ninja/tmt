// Package edsig is the one strict Ed25519 verifier shared by Remote pairing
// and release-index authentication.
package edsig

import "crypto/ed25519"

// Verify verifies an ordinary Ed25519 signature over canonical bytes.
// The standard library checks the public point, canonical S, and exact R.
// The encoding checks here also require a canonical, non-small-order public
// key and R.
func Verify(key, message, signature []byte) bool {
	return len(key) == ed25519.PublicKeySize && len(signature) == ed25519.SignatureSize &&
		admittedEdwardsEncoding([32]byte(key)) && admittedEdwardsEncoding([32]byte(signature[:32])) &&
		ed25519.Verify(ed25519.PublicKey(key), message, signature)
}

func admittedEdwardsEncoding(encoded [32]byte) bool {
	// Mask x's sign to compare little-endian y with the field prime 2^255-19.
	encoded[31] &= 0x7f
	for i := len(encoded) - 1; i >= 0; i-- {
		p := byte(0xff)
		switch i {
		case 31:
			p = 0x7f
		case 0:
			p = 0xed
		}
		if encoded[i] > p {
			return false
		}
		if encoded[i] < p {
			return !smallOrderY(encoded)
		}
	}
	return false
}

func smallOrderY(y [32]byte) bool {
	// The eight Edwards25519 torsion points have these five y coordinates.
	// These are the compressed y values of EIGHT_TORSION in the Rust peer's
	// curve25519-dalek 5.0.0, with the encoded x sign removed. The sign mask
	// also excludes the noncanonical negative signs for x=0 at y=±1.
	switch y {
	case [32]byte{}, [32]byte{1},
		[32]byte{0x26, 0xe8, 0x95, 0x8f, 0xc2, 0xb2, 0x27, 0xb0, 0x45, 0xc3, 0xf4, 0x89, 0xf2, 0xef, 0x98, 0xf0,
			0xd5, 0xdf, 0xac, 0x05, 0xd3, 0xc6, 0x33, 0x39, 0xb1, 0x38, 0x02, 0x88, 0x6d, 0x53, 0xfc, 0x05},
		[32]byte{0xc7, 0x17, 0x6a, 0x70, 0x3d, 0x4d, 0xd8, 0x4f, 0xba, 0x3c, 0x0b, 0x76, 0x0d, 0x10, 0x67, 0x0f,
			0x2a, 0x20, 0x53, 0xfa, 0x2c, 0x39, 0xcc, 0xc6, 0x4e, 0xc7, 0xfd, 0x77, 0x92, 0xac, 0x03, 0x7a},
		[32]byte{0xec, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff,
			0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f}:
		return true
	default:
		return false
	}
}
