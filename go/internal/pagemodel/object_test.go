package colabmodel

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"testing"
)

type objectVector struct {
	Header, Ciphertext, Signature, EnvelopeHash, Master, Seed, Key, Public, Plaintext string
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

func TestBinaryEnvelopeV2LayoutAndMutations(t *testing.T) {
	v, raw := objectFixture(t)
	env, err := ParseObjectJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	wire := env.Bytes()
	start := 7 + len(vectorHex(t, v.Header)) + 64
	if len(wire) != start+len(vectorHex(t, v.Ciphertext)) || !bytes.HasPrefix(wire, []byte("TCOB\x02")) {
		t.Fatal("wrong binary envelope layout")
	}
	back, err := ParseObjectBytes(wire)
	if err != nil {
		t.Fatal(err)
	}
	want, err := env.signatureInput()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := back.signatureInput(); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("changed signature input: %v", err)
	}
	reject := func(name string, input []byte) {
		t.Helper()
		if _, err := ParseObjectBytes(input); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	reject("JSON", raw)
	reject("short tag", wire[:start+15])
	for _, c := range []struct {
		name   string
		offset int
		value  byte
	}{
		{"magic", 0, 'X'}, {"old version", 4, 1}, {"future version", 4, 3}, {"oversize header", 5, 255},
	} {
		changed := bytes.Clone(wire)
		changed[c.offset] = c.value
		reject(c.name, changed)
	}
	empty := bytes.Clone(wire)
	clear(empty[5:7])
	reject("empty header", empty)
}

func TestFreshSealsAndFrozenRetry(t *testing.T) {
	v, _ := objectFixture(t)
	h, err := DecodeObjectHeader(vectorHex(t, v.Header))
	if err != nil {
		t.Fatal(err)
	}
	secret, seed := [32]byte(vectorHex(t, v.Master)), [32]byte(vectorHex(t, v.Seed))
	body := []byte("same text")
	seal := func() *ObjectEnvelope {
		t.Helper()
		e, err := SealObject(h.Context, secret, seed, body)
		if err != nil {
			t.Fatal(err)
		}
		plain, err := e.OpenObject(h.Context, secret, SigningPublicKey(seed))
		if err != nil || !bytes.Equal(plain, body) {
			t.Fatalf("fresh seal: %q, %v", plain, err)
		}
		return e
	}
	a, b := seal(), seal()
	if bytes.Equal(a.header, b.header) || bytes.Equal(a.ciphertext, b.ciphertext) {
		t.Fatal("reused header or ciphertext")
	}
	raw, err := a.JSONV1()
	if err != nil {
		t.Fatal(err)
	}
	retry, err := ParseObjectJSON(raw)
	if err != nil || !bytes.Equal(a.Bytes(), retry.Bytes()) {
		t.Fatalf("retry changed envelope: %v", err)
	}
	if _, err := SealObject(h.Context, secret, seed, make([]byte, 256*1024+1)); err == nil {
		t.Fatal("accepted oversized update")
	}
}

func TestObjectSubstitutionAndSignedNamespaceRelabel(t *testing.T) {
	v, raw := objectFixture(t)
	env, err := ParseObjectJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	h, err := env.Header()
	if err != nil {
		t.Fatal(err)
	}
	master, public := [32]byte(vectorHex(t, v.Master)), [32]byte(vectorHex(t, v.Public))
	reject := func(name string, e *ObjectEnvelope, ctx ObjectContext, key, signer [32]byte) {
		t.Helper()
		if plain, err := e.OpenObject(ctx, key, signer); err == nil || len(plain) != 0 {
			t.Errorf("accepted %s", name)
		}
	}
	wrong := [32]byte(bytes.Repeat([]byte{9}, 32))
	reject("secret", env, h.Context, wrong, public)
	reject("signer", env, h.Context, master, SigningPublicKey(wrong))
	changed := *env
	changed.signature[0] ^= 1
	reject("signature", &changed, h.Context, master, public)
	changed = *env
	changed.ciphertext = bytes.Clone(env.ciphertext)
	changed.ciphertext[0] ^= 1
	reject("ciphertext", &changed, h.Context, master, public)
	h.Context.Namespace = "own"
	reject("namespace", env, h.Context, master, public)
	// Prove the relabeled header has a valid signature before testing AEAD.
	changed = *env
	changed.header, err = h.Encode()
	if err != nil {
		t.Fatal(err)
	}
	input, err := changed.signatureInput()
	if err != nil {
		t.Fatal(err)
	}
	changed.signature = [64]byte(ed25519.Sign(ed25519.NewKeyFromSeed(vectorHex(t, v.Seed)), input))
	if !VerifySignature(public[:], input, changed.signature[:]) {
		t.Fatal("invalid relabel control")
	}
	reject("signed relabel", &changed, h.Context, master, public)
	fields, err := splitFields(env.header, 13, 1024)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := frame(append(fields[:7], fields[8:]...)...)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeObjectHeader(legacy); err == nil {
		t.Fatal("accepted header without namespace")
	}
	owner := [32]byte(vectorHex(t, "03a107bff3ce10be1d70dd18e74bc09967e4d6309ba50d5f1ddc8664125531b8"))
	if space, err := SpaceID(owner); err != nil || space != h.Context.Space {
		t.Fatalf("space %q: %v", space, err)
	}
}

func TestFoldHeaderAndCoveredDeviceAdmission(t *testing.T) {
	const signer = "50000000-0000-4000-8000-000000000001"
	v, _ := objectFixture(t)
	update, err := DecodeObjectHeader(vectorHex(t, v.Header))
	if err != nil {
		t.Fatal(err)
	}
	covered := update.Context.AuthorDevice
	signerSeed, coveredSeed, secret := [32]byte{1}, [32]byte{2}, [32]byte{3}
	signerKey, coveredKey := SigningPublicKey(signerSeed), SigningPublicKey(coveredSeed)
	seal := func(ctx ObjectContext) *ObjectEnvelope {
		t.Helper()
		e, err := SealObject(ctx, secret, coveredSeed, []byte("anchor"))
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	anchor := seal(update.Context)
	ctx := update.Context
	ctx.Kind, ctx.AuthorDevice = "fold", signer
	ctx.PrevHash, err = anchor.Hash()
	if err != nil {
		t.Fatal(err)
	}
	fold, err := SealFold(ctx, covered, secret, signerSeed, []byte("checkpoint"))
	if err != nil {
		t.Fatal(err)
	}
	header, err := fold.Header()
	if err != nil || header.CoveredDevice == nil || *header.CoveredDevice != covered || header.Context != ctx {
		t.Fatalf("invalid fold header: %v", err)
	}
	for _, row := range []struct {
		env    *ObjectEnvelope
		fields int
	}{{anchor, 13}, {fold, 14}} {
		if _, err := splitFields(row.env.header, row.fields, 1024); err != nil {
			t.Fatal(err)
		}
		if _, err := splitFields(row.env.header, 27-row.fields, 1024); err == nil {
			t.Fatal("wrong field count accepted")
		}
	}
	for _, row := range []struct {
		kind, device, seq string
		valid             bool
	}{
		{"fold", signer, "1", true}, {"fold", "", "1", false}, {"checkpoint", covered, "1", false},
		{"update", covered, "2", false}, {"fold", "not-a-device", "1", false}, {"fold", covered, "0", false},
	} {
		h := header
		h.Context.Kind, h.Context.StreamSeq = row.kind, row.seq
		h.CoveredDevice = &row.device
		if row.device == "" {
			h.CoveredDevice = nil
		}
		if _, err := h.Encode(); (err == nil) != row.valid {
			t.Errorf("%+v: %v", row, err)
		}
	}
	if got, err := fold.OpenFold(ctx, covered, secret, signerKey); err != nil || string(got) != "checkpoint" {
		t.Fatalf("fold open: %q, %v", got, err)
	}
	if _, err := fold.OpenFold(ctx, covered, secret, coveredKey); err == nil {
		t.Error("accepted wrong signer")
	}
	if _, err := fold.OpenFold(ctx, signer, secret, signerKey); err == nil {
		t.Error("accepted wrong covered device")
	}
	if _, err := fold.OpenFold(ctx, covered, [32]byte{8}, signerKey); err == nil {
		t.Error("accepted wrong secret")
	}
	if _, err := fold.OpenObject(ctx, secret, signerKey); err == nil {
		t.Error("opened fold as plain object")
	}
	if _, err := anchor.OpenFold(update.Context, covered, secret, coveredKey); err == nil {
		t.Error("opened update as fold")
	}
	if err := CheckFoldAnchor(header, anchor, coveredKey); err != nil {
		t.Fatal(err)
	}
	if CheckFoldAnchor(header, anchor, signerKey) == nil || CheckFoldAnchor(update, anchor, coveredKey) == nil || CheckFoldAnchor(header, seal(update.Context), coveredKey) == nil {
		t.Fatal("anchor accepted wrong key, non-fold or different head")
	}
	// Bind the changed hash too, so each semantic rejection stands on its own.
	for name, change := range map[string]func(*ObjectContext){
		"author":   func(c *ObjectContext) { c.AuthorDevice = signer },
		"kind":     func(c *ObjectContext) { c.Kind = "checkpoint" },
		"page":     func(c *ObjectContext) { c.Page = signer },
		"sequence": func(c *ObjectContext) { c.StreamSeq = "99" },
	} {
		c := update.Context
		change(&c)
		other := seal(c)
		h := header
		h.Context.PrevHash, err = other.Hash()
		if err != nil {
			t.Fatal(err)
		}
		if CheckFoldAnchor(h, other, coveredKey) == nil {
			t.Errorf("accepted wrong anchor %s", name)
		}
	}
}
