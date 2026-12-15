package colabmodel

import (
	"bufio"
	"bytes"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestColabStrictSignaturePolicyMatchesCommitted829Corpus(t *testing.T) {
	f, err := os.Open(filepath.Join(vectorsDir, "ed25519-829.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var count, accepted, smallOrder, noncanonical, mixedOrder int
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var row struct {
			Name, Public, Message, Signature string
			NativePolicy                     *bool
		}
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		if row.NativePolicy == nil {
			t.Fatalf("%s missing native policy", row.Name)
		}
		count++
		if *row.NativePolicy {
			accepted++
		}
		t.Run(row.Name, func(t *testing.T) {
			public := vectorHex(t, row.Public)
			switch {
			case strings.HasPrefix(row.Name, "small-A-") && strings.HasSuffix(row.Name, "identity-R-zero-S-forgery"):
				smallOrder++
				if ValidSigningKey(public) {
					t.Fatal("admitted a small-order public point")
				}
			case strings.HasPrefix(row.Name, "noncanonical-A-"):
				noncanonical++
				if ValidSigningKey(public) {
					t.Fatal("admitted an unreduced public point")
				}
			case row.Name == "mixed-A1-R1":
				mixedOrder++
				if !ValidSigningKey(public) {
					t.Fatal("refused a mixed-order public point")
				}
			}
			message := vectorHex(t, row.Message)
			signature := vectorHex(t, row.Signature)
			for range 2 {
				if got := VerifySignature(public, message, signature); got != *row.NativePolicy {
					t.Fatalf("verified = %t; want %t", got, *row.NativePolicy)
				}
			}
		})
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if count != 148 || accepted != 9 {
		t.Fatalf("rows = %d, accepted = %d; want 148 and 9", count, accepted)
	}
	if smallOrder != 8 || noncanonical != 19 || mixedOrder != 1 {
		t.Fatalf("point admission rows: small-order %d, unreduced %d, mixed-order %d; want 8, 19, 1",
			smallOrder, noncanonical, mixedOrder)
	}
	// The native public-point oracle also checks a nonsquare at y=2.
	if invalid := [32]byte{2}; ValidSigningKey(invalid[:]) {
		t.Fatal("admitted a public point whose x cannot be recovered")
	}
}

func TestColabNamespaceObjectMatchesIndependentCiphertextSignatureAndHash(t *testing.T) {
	v, raw := objectFixture(t)
	env, err := ParseObjectJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	header, err := env.Header()
	if err != nil {
		t.Fatal(err)
	}
	master := [32]byte(vectorHex(t, v.Master))
	key, err := deriveObjectKey(master, env.header)
	if err != nil || !bytes.Equal(key, vectorHex(t, v.Key)) {
		t.Fatalf("key derivation mismatch: %v", err)
	}
	public := [32]byte(vectorHex(t, v.Public))
	plain, err := env.OpenObject(header.Context, master, public)
	if err != nil || !bytes.Equal(plain, vectorHex(t, v.Plaintext)) {
		t.Fatalf("plaintext mismatch: %v", err)
	}
	wrong := header.Context
	wrong.Epoch = "2"
	if _, err := env.OpenObject(wrong, master, public); err == nil {
		t.Fatal("accepted another epoch")
	}
	bin, err := ParseObjectBytes(env.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	plain, err = bin.OpenObject(header.Context, master, public)
	if err != nil || !bytes.Equal(plain, vectorHex(t, v.Plaintext)) {
		t.Fatalf("v2 plaintext mismatch: %v", err)
	}
}

// tmt-colab-model/src/crypto.rs: a_kept_success_never_answers_for_other_bytes.
func TestSignatureCacheBindsKeyMessageAndSignature(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	public := key.Public().(ed25519.PublicKey)
	other := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{8}, ed25519.SeedSize)).Public().(ed25519.PublicKey)
	message := []byte("statement")
	signature := ed25519.Sign(key, message)
	forged := bytes.Clone(signature)
	forged[0] ^= 1
	for range 2 {
		if !VerifySignature(public, message, signature) {
			t.Fatal("valid statement rejected")
		}
	}
	for range 2 {
		if VerifySignature(public, []byte("statement!"), signature) {
			t.Fatal("accepted another message")
		}
		if VerifySignature(public, message, forged) {
			t.Fatal("accepted another signature")
		}
		if VerifySignature(other, message, signature) {
			t.Fatal("accepted another key")
		}
	}
}

func TestCanonical829EncodingKnownAnswers(t *testing.T) {
	f, err := os.Open(filepath.Join(vectorsDir, "encoding-829.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	var signed, tagged int
	for scanner.Scan() {
		var row struct {
			Label, Hex, Public, Signature, Digest, Key, Tag string
			Fields                                          []string
		}
		if err := json.Unmarshal(scanner.Bytes(), &row); err != nil {
			t.Fatal(err)
		}
		fields := [][]byte{[]byte(row.Label), []byte("1")}
		for _, part := range row.Fields {
			fields = append(fields, vectorHex(t, part))
		}
		raw, err := frame(fields...)
		if err != nil || !bytes.Equal(raw, vectorHex(t, row.Hex)) {
			t.Fatalf("%s frame mismatch: %v", row.Label, err)
		}
		if row.Signature != "" {
			signed++
			digest := sha256.Sum256(raw)
			if !VerifySignature(vectorHex(t, row.Public), raw, vectorHex(t, row.Signature)) || !bytes.Equal(digest[:], vectorHex(t, row.Digest)) {
				t.Fatalf("%s signature or digest mismatch", row.Label)
			}
		} else {
			tagged++
			mac := hmac.New(sha256.New, vectorHex(t, row.Key))
			mac.Write(raw)
			if !hmac.Equal(mac.Sum(nil), vectorHex(t, row.Tag)) {
				t.Fatalf("%s tag mismatch", row.Label)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	if signed != 10 || tagged != 5 {
		t.Fatalf("got %d signatures and %d tags", signed, tagged)
	}
}
