package remoteprotocol

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

const vectorSeed = "9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60"

func signatureFixtureHex(t *testing.T, s string) []byte {
	t.Helper()
	data, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestRemoteSignaturesMatchWebCryptoAndNativeVectors(t *testing.T) {
	file, err := os.ReadFile("../../../extensions/tmt-remote/rust/tmt-remote/tests/fixtures/webcrypto-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Cases []struct{ Name, Message, Signature string }
	}
	if err := json.Unmarshal(file, &vectors); err != nil || len(vectors.Cases) == 0 {
		t.Fatalf("invalid vectors: %v", err)
	}
	signer := ed25519.NewKeyFromSeed(signatureFixtureHex(t, vectorSeed))
	public := signer.Public().(ed25519.PublicKey)
	for _, vector := range vectors.Cases {
		t.Run(vector.Name, func(t *testing.T) {
			message := signatureFixtureHex(t, vector.Message)
			want := signatureFixtureHex(t, vector.Signature)
			if signature := ed25519.Sign(signer, message); !bytes.Equal(signature, want) {
				t.Fatalf("deterministic signature = %x, want %x", signature, want)
			}
			if !VerifySignature(public, message, want) {
				t.Fatal("fixed signature was refused")
			}
			for i := range message {
				message[i] ^= 1
				if VerifySignature(public, message, want) {
					t.Fatalf("accepted a change at transcript byte %d", i)
				}
				message[i] ^= 1
			}
		})
	}
}

func TestRemoteStrictSignaturePointAndScalarRefusals(t *testing.T) {
	signer := ed25519.NewKeyFromSeed(signatureFixtureHex(t, vectorSeed))
	key := signer.Public().(ed25519.PublicKey)
	signature := signatureFixtureHex(t, "e5564300c360ac729086e2cc806e828a84877f1eb8e5d974d873e065224901555fb8821590a33bacc61e39701cf9b46bd25bf5f0595bbe24655141438e7a100b")
	if !VerifySignature(key, nil, signature) {
		t.Fatal("RFC 8032 known-answer vector was refused")
	}
	for _, pointHex := range []string{
		"0000000000000000000000000000000000000000000000000000000000000000",
		"0100000000000000000000000000000000000000000000000000000000000000",
		"26e8958fc2b227b045c3f489f2ef98f0d5dfac05d3c63339b13802886d53fc05",
		"c7176a703d4dd84fba3c0b760d10670f2a2053fa2c39ccc64ec7fd7792ac037a",
		"ecffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"edffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"eeffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
		"efffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff7f",
	} {
		point := signatureFixtureHex(t, pointHex)
		for range 2 {
			if admittedEdwardsEncoding([32]byte(point)) {
				t.Fatalf("accepted a weak or noncanonical encoded point %x", point)
			}
			altered := bytes.Clone(signature)
			copy(altered[:32], point)
			if VerifySignature(point, nil, signature) || VerifySignature(key, nil, altered) {
				t.Fatalf("accepted point %x in key or R", point)
			}
			point[31] ^= 0x80
		}
	}
	if VerifySignature(key[:31], nil, signature) || VerifySignature(key, nil, signature[:63]) {
		t.Fatal("accepted an invalid field length")
	}
	order := signatureFixtureHex(t, "edd3f55c1a631258d69cf7a2def9de14"+
		"00000000000000000000000000000010")
	scalar := bytes.Clone(signature)
	var carry uint16
	for i, b := range order {
		sum := uint16(scalar[32+i]) + uint16(b) + carry
		scalar[32+i], carry = byte(sum), sum>>8
	}
	if VerifySignature(key, nil, scalar) {
		t.Fatal("accepted noncanonical S")
	}
}
