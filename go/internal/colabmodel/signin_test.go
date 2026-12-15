package colabmodel

import (
	"bytes"
	"crypto/ed25519"
	"testing"
)

func TestColabSignInMatchesCommittedProofAndPossession(t *testing.T) {
	var v struct{ Code, SignIn, Proof, Possession, PossessionSignature string }
	readVector(t, "model-v1.json", &v)
	raw := vectorHex(t, v.SignIn)
	signIn, err := DecodeSignIn(raw)
	if err != nil {
		t.Fatal(err)
	}
	reencoded, err := signIn.Encode()
	if err != nil || !bytes.Equal(reencoded, raw) {
		t.Fatalf("sign in frame mismatch: %v", err)
	}
	code := [16]byte(vectorHex(t, v.Code))
	proof, err := signIn.Proof(code)
	if err != nil || !bytes.Equal(proof[:], vectorHex(t, v.Proof)) {
		t.Fatalf("proof mismatch: %v", err)
	}
	possession, err := signIn.PossessionInput()
	if err != nil || !bytes.Equal(possession, vectorHex(t, v.Possession)) {
		t.Fatalf("possession frame mismatch: %v", err)
	}
	signature := vectorHex(t, v.PossessionSignature)
	if err := signIn.Verify(code, proof[:], signature); err != nil {
		t.Fatal(err)
	}
	other := ed25519.Sign(ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, 32)), possession)
	if err := signIn.Verify(code, proof[:], other); err == nil {
		t.Fatal("accepted another device signature")
	}
	code[0] ^= 1
	if err := signIn.Verify(code, proof[:], signature); err == nil {
		t.Fatal("accepted another code")
	}
}
