package colabmodel

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

type objectVector struct {
	Header, Ciphertext, Signature, EnvelopeHash, Master, Key, Public, Plaintext string
}

func objectFixture(t *testing.T) (objectVector, []byte) {
	t.Helper()
	var v objectVector
	readVector(t, "model-v1.json", &v)
	raw, err := json.Marshal(objectWire{
		Header:     binaryEncoding.EncodeToString(vectorHex(t, v.Header)),
		Nonce:      "AAAAAAAAAAAAAAAA",
		Ciphertext: binaryEncoding.EncodeToString(vectorHex(t, v.Ciphertext)),
		Signature:  binaryEncoding.EncodeToString(vectorHex(t, v.Signature)),
	})
	if err != nil {
		t.Fatal(err)
	}
	return v, raw
}

func TestColabObjectWireMatchesCommittedVector(t *testing.T) {
	v, raw := objectFixture(t)
	env, err := ParseObjectJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	header, err := env.Header()
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := header.Encode()
	if err != nil || !bytes.Equal(encoded, vectorHex(t, v.Header)) {
		t.Fatalf("header = %x, %v; want %s", encoded, err, v.Header)
	}
	bin, err := ParseObjectBytes(env.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []*ObjectEnvelope{env, bin} {
		sum, err := row.Hash()
		if err != nil || !bytes.Equal(sum[:], vectorHex(t, v.EnvelopeHash)) {
			t.Fatalf("hash = %x, %v; want %s", sum, err, v.EnvelopeHash)
		}
		canonical, err := row.JSONV1()
		if err != nil || !bytes.Equal(canonical, raw) {
			t.Fatalf("JSON = %s, %v; want %s", canonical, err, raw)
		}
	}
}

func TestColabStrictObjectWire(t *testing.T) {
	v, raw := objectFixture(t)
	wire := string(raw)
	rows := map[string]string{
		"duplicate":     strings.Replace(wire, "{", `{"nonce":"AAAAAAAAAAAAAAAA",`, 1),
		"unknown":       strings.Replace(wire, "{", `{"unknown":true,`, 1),
		"trailing":      wire + "x",
		"nonzero nonce": strings.Replace(wire, "AAAAAAAAAAAAAAAA", "AAAAAAAAAAAAAAAB", 1),
	}
	for _, field := range []string{"header", "ciphertext", "signature"} {
		var w map[string]string
		if err := json.Unmarshal(raw, &w); err != nil {
			t.Fatal(err)
		}
		w[field] += "="
		modified, err := json.Marshal(w)
		if err != nil {
			t.Fatal(err)
		}
		rows["padded "+field] = string(modified)
	}
	for name, input := range rows {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseObjectJSON([]byte(input)); err == nil {
				t.Fatal("accepted invalid wire")
			}
		})
	}
	if _, err := decodeBinary("AB", 1); err == nil {
		t.Fatal("accepted noncanonical tail bits")
	}
	if _, err := decodeBinary("AA", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := parseDecimal("18446744073709551616", false); err == nil {
		t.Fatal("accepted overflowing decimal")
	}
	if _, err := parseDecimal("18446744073709551615", false); err != nil {
		t.Fatal(err)
	}
	if ValidGeneratedID("00000000-0000-0000-0000-000000000000") {
		t.Fatal("accepted null generated ID")
	}
	id := "00000000-0000-4000-8000-000000000002"
	if _, err := encodeIDList([]string{id, id}, false); err == nil {
		t.Fatal("accepted repeated ID")
	}
	for _, header := range [][]byte{
		append(vectorHex(t, v.Header), 0),
		append([]byte{255, 255, 255, 255}, vectorHex(t, v.Header)[4:]...),
	} {
		if _, err := DecodeObjectHeader(header); err == nil {
			t.Fatal("accepted invalid header")
		}
	}
}
