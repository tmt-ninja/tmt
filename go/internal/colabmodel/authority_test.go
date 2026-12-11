package colabmodel

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"testing"
)

type authorityVector struct {
	Seed, RecipientSeed, EpochKey, Public, StatementHash, ChainDigest string
	Space, LinkID, LinkSeed, LinkSigningPublic, LinkEncryptionPublic  string
	JoinProof, LinkRulesToken                                         string
	Wrap, Chain                                                       json.RawMessage
	LinkDevice, LinkHostedDevice                                      struct {
		ID, ChainDigest string
		Chain           json.RawMessage
	}
}

func authorityFixture(t *testing.T) (authorityVector, *WrapEnvelope, WrapHeader, RecipientKey) {
	t.Helper()
	var v authorityVector
	readVector(t, "authority-v1.json", &v)
	w, err := ParseWrapJSON(v.Wrap)
	if err != nil {
		t.Fatal(err)
	}
	h, err := w.Header()
	if err != nil {
		t.Fatal(err)
	}
	r, err := NewRecipientKey([32]byte(vectorHex(t, v.RecipientSeed)))
	if err != nil {
		t.Fatal(err)
	}
	return v, w, h, r
}

func TestColabIndependentWrapChainAndLinkKnownAnswers(t *testing.T) {
	v, wrap, header, recipient := authorityFixture(t)
	owner := [32]byte(vectorHex(t, v.Public))
	got, err := wrap.Open(header, recipient, owner)
	if err != nil || got != [32]byte(vectorHex(t, v.EpochKey)) {
		t.Fatalf("opened wrap does not match the frozen key: %v", err)
	}

	chain, err := ParseCertificateChain(v.Chain)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := chain.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	statement := [32]byte(vectorHex(t, v.StatementHash))
	if err := chain.Verify(statement, cert, owner); err != nil {
		t.Fatal(err)
	}
	digest, err := chain.Digest()
	if err != nil || digest != [32]byte(vectorHex(t, v.ChainDigest)) {
		t.Fatalf("chain digest mismatch: %v", err)
	}

	seed := [32]byte(vectorHex(t, v.LinkSeed))
	keys, err := DeriveLinkKeys(seed, v.Space, v.LinkID)
	if err != nil {
		t.Fatal(err)
	}
	if keys.SigningPublic() != [32]byte(vectorHex(t, v.LinkSigningPublic)) ||
		keys.Recipient().PublicKey() != [32]byte(vectorHex(t, v.LinkEncryptionPublic)) ||
		keys.JoinProof() != [32]byte(vectorHex(t, v.JoinProof)) || keys.RulesToken() != v.LinkRulesToken {
		t.Fatal("derived link keys do not match the frozen answers")
	}
	for _, row := range []struct {
		transport  LinkTransport
		id, digest string
		wire       json.RawMessage
	}{
		{LinkDoor, v.LinkDevice.ID, v.LinkDevice.ChainDigest, v.LinkDevice.Chain},
		{LinkHosted, v.LinkHostedDevice.ID, v.LinkHostedDevice.ChainDigest, v.LinkHostedDevice.Chain},
	} {
		want, err := ParseCertificateChain(row.wire)
		if err != nil {
			t.Fatal(err)
		}
		link, err := LinkDeviceChain(seed, v.Space, v.LinkID, "1", statement, row.transport)
		if err != nil {
			t.Fatal(err)
		}
		if link.issuerStatement != want.issuerStatement || link.signature != want.signature ||
			!bytes.Equal(link.certificate, want.certificate) {
			t.Fatalf("derived chain for %s does not match the frozen chain", row.id)
		}
		sum, err := link.Digest()
		if err != nil || sum != [32]byte(vectorHex(t, row.digest)) {
			t.Fatalf("chain digest for %s: %v", row.id, err)
		}
	}
}

func TestColabFreshWrapsAndLowOrderDHAfterOwnerAuthentication(t *testing.T) {
	v, _, header, recipient := authorityFixture(t)
	owner := [32]byte(vectorHex(t, v.Public))
	seed := [32]byte(vectorHex(t, v.Seed))
	epoch := [32]byte(vectorHex(t, v.EpochKey))
	signer := ed25519.NewKeyFromSeed(seed[:])
	a, err := SealWrap(header, epoch, seed)
	if err != nil {
		t.Fatal(err)
	}
	b, err := SealWrap(header, epoch, seed)
	if err != nil {
		t.Fatal(err)
	}
	if a.enc == b.enc {
		t.Fatal("reused ephemeral encapsulation")
	}
	for _, w := range []*WrapEnvelope{a, b} {
		got, err := w.Open(header, recipient, owner)
		if err != nil || got != epoch {
			t.Fatalf("could not open fresh wrap: %v", err)
		}
	}

	for _, low := range [][32]byte{{}, {1}} {
		changedHeader := header
		changedHeader.RecipientKey = low
		if _, err := SealWrap(changedHeader, epoch, seed); err == nil {
			t.Fatal("sealed to a low-order recipient")
		}
		changed := *a
		changed.enc = low
		input, err := changed.signatureInput()
		if err != nil {
			t.Fatal(err)
		}
		changed.signature = [64]byte(ed25519.Sign(signer, input))
		if err := changed.VerifyOwner(owner); err != nil {
			t.Fatalf("fixture must authenticate before DH: %v", err)
		}
		if _, err := changed.Open(header, recipient, owner); err == nil {
			t.Fatal("opened a valid owner's wrap with a low-order encapsulation")
		}
	}
}
