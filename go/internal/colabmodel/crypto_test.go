package colabmodel

import (
	"bufio"
	"bytes"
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
