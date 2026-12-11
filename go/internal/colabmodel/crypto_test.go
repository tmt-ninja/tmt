package colabmodel

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestColabStrictSignaturePolicyMatchesCommitted829Corpus(t *testing.T) {
	f, err := os.Open(filepath.Join(vectorsDir, "ed25519-829.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var count, accepted int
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
