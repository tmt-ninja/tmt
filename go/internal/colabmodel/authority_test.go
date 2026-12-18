package colabmodel

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"testing"
)

type authorityVector struct {
	Statement, ForwardWrap, HistoryWrongOwner json.RawMessage
	Payload                                   string
	HistoryCases                              []struct {
		Name, Operation, Payload string
		Accepted                 *bool
		Envelope                 json.RawMessage
	}
	HistoryJoin struct {
		RecipientSeed string
		MemberAdd     json.RawMessage
		WrapLists     [][]string
	}
	Seed, RecipientSeed, EpochKey, Public, StatementHash, ChainDigest              string
	Space, Page, Device, LinkID, LinkSeed, LinkSigningPublic, LinkEncryptionPublic string
	JoinProof, LinkRulesToken                                                      string
	Wrap, Chain                                                                    json.RawMessage
	LinkDevice, LinkHostedDevice                                                   struct {
		ID, ChainDigest, SigningPublic string
		Chain                          json.RawMessage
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
	door, hosted := v.LinkDevice, v.LinkHostedDevice
	if door.ID == hosted.ID || door.SigningPublic == hosted.SigningPublic || door.ChainDigest == hosted.ChainDigest {
		t.Fatal("link transports share a device, key or chain")
	}
	for _, row := range []struct {
		transport           LinkTransport
		id, digest, signing string
		wire                json.RawMessage
	}{
		{LinkDoor, v.LinkDevice.ID, v.LinkDevice.ChainDigest, v.LinkDevice.SigningPublic, v.LinkDevice.Chain},
		{LinkHosted, v.LinkHostedDevice.ID, v.LinkHostedDevice.ChainDigest, v.LinkHostedDevice.SigningPublic, v.LinkHostedDevice.Chain},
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
		device, err := link.Certificate()
		if err != nil || device.IssuerKind != "link" || device.IssuerID != v.LinkID || device.DeviceID != row.id ||
			device.SigningKey != [32]byte(vectorHex(t, row.signing)) || device.IssuedAt != 0 || device.ExpiresAt != 9_007_199_254_740_991 ||
			!ValidGeneratedID(row.id) || row.id[14] != '4' || !bytes.ContainsAny([]byte(row.id[19:20]), "89ab") {
			t.Fatalf("invalid link certificate for %s: %v", row.id, err)
		}
		if err := link.Verify(statement, device, keys.SigningPublic()); err != nil {
			t.Fatal(err)
		}
		for _, other := range [][2][32]byte{{{7}, statement}, {seed, {9}}} {
			changed, err := LinkDeviceChain(other[0], v.Space, v.LinkID, "1", other[1], row.transport)
			if err != nil {
				t.Fatal(err)
			}
			digest, err := changed.Digest()
			if err != nil || digest == [32]byte(vectorHex(t, row.digest)) {
				t.Fatalf("changed seed or statement: %v", err)
			}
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

func TestWrapBindsEpochRecipientOwnerAndWire(t *testing.T) {
	v, w, h, r := authorityFixture(t)
	owner := [32]byte(vectorHex(t, v.Public))
	wrong, err := NewRecipientKey([32]byte{9})
	if err != nil {
		t.Fatal(err)
	}
	other := h
	other.Epoch = "2"
	if _, err := w.Open(other, r, owner); err == nil {
		t.Error("wrong epoch")
	}
	if _, err := w.Open(h, wrong, owner); err == nil {
		t.Error("wrong recipient")
	}
	if _, err := w.Open(h, r, [32]byte{9}); err == nil {
		t.Error("wrong owner")
	}
	for _, field := range []string{"enc", "ciphertext", "signature"} {
		changed := *w
		data := map[string][]byte{"enc": changed.enc[:], "ciphertext": changed.ciphertext[:], "signature": changed.signature[:]}[field]
		data[0] ^= 1
		if _, err := changed.Open(h, r, owner); err == nil {
			t.Errorf("accepted changed %s", field)
		}
		var wire map[string]string
		if err := json.Unmarshal(v.Wrap, &wire); err != nil {
			t.Fatal(err)
		}
		wire[field] = binaryEncoding.EncodeToString(data[1:])
		raw, err := json.Marshal(wire)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ParseWrapJSON(raw); err == nil {
			t.Errorf("accepted short %s", field)
		}
	}
}

func TestWrapAndChainRequireExactFields(t *testing.T) {
	v, _, _, _ := authorityFixture(t)
	for _, row := range []struct {
		raw   []byte
		field string
		parse func([]byte) error
	}{
		{v.Wrap, "enc", func(b []byte) error { _, e := ParseWrapJSON(b); return e }},
		{v.Chain, "version", func(b []byte) error { _, e := ParseCertificateChain(b); return e }},
	} {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(row.raw, &fields); err != nil {
			t.Fatal(err)
		}
		for _, extra := range []string{`"extra":true,`, `"` + row.field + `":` + string(fields[row.field]) + ","} {
			if row.parse(append([]byte("{"+extra), row.raw[1:]...)) == nil {
				t.Errorf("accepted extra or duplicate field in %s", row.field)
			}
		}
		delete(fields, row.field)
		missing, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		if row.parse(missing) == nil {
			t.Errorf("accepted missing %s", row.field)
		}
	}
}

func TestCertificateRequiresLiveStatementAndExactRevision(t *testing.T) {
	v, _, _, _ := authorityFixture(t)
	chain, err := ParseCertificateChain(v.Chain)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := chain.Certificate()
	if err != nil {
		t.Fatal(err)
	}
	statement, owner := [32]byte(vectorHex(t, v.StatementHash)), [32]byte(vectorHex(t, v.Public))
	if err := chain.Verify(statement, cert, owner); err != nil {
		t.Fatal(err)
	}
	if chain.Verify([32]byte{9}, cert, owner) == nil || chain.Verify(statement, cert, [32]byte{9}) == nil {
		t.Fatal("accepted different statement or issuer")
	}
	wrong := cert
	wrong.MembershipRevision = "2"
	if chain.Verify(statement, wrong, owner) == nil {
		t.Fatal("accepted different revision")
	}
	wrong = cert
	wrong.ExpiresAt = wrong.IssuedAt
	if _, err := wrong.Encode(); err == nil {
		t.Fatal("accepted empty validity interval")
	}
	if _, err := DecodeCertificate(append(bytes.Clone(chain.certificate), 0)); err == nil {
		t.Fatal("accepted trailing byte")
	}
	var wire certificateWire
	if err := json.Unmarshal(v.Chain, &wire); err != nil {
		t.Fatal(err)
	}
	wire.Version = 2
	raw, err := json.Marshal(wire)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParseCertificateChain(raw); err == nil {
		t.Fatal("accepted version 2")
	}
	chain.signature[0] ^= 1
	if chain.Verify(statement, cert, owner) == nil {
		t.Fatal("accepted altered signature")
	}
}

func (v authorityVector) genesis(t *testing.T) StatementHead {
	t.Helper()
	stmt, err := ParseStatementJSON(v.Statement)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := stmt.VerifyNext(v.Space, [32]byte(vectorHex(t, v.Public)), nil)
	if err != nil {
		t.Fatal(err)
	}
	return verified.Head
}

func TestHistoryJoinReopensEarlierEpochAcrossWrapLists(t *testing.T) {
	v, _, _, _ := authorityFixture(t)
	head := v.genesis(t)
	root := [32]byte(vectorHex(t, v.Public))
	join := v.HistoryJoin
	stmt, err := ParseStatementJSON(join.MemberAdd)
	if err != nil {
		t.Fatal(err)
	}
	added, err := stmt.VerifyNext(v.Space, root, &head)
	if err != nil || added.Head.Revision != 2 {
		t.Fatalf("history join: %v", err)
	}
	recipient, err := NewRecipientKey([32]byte(vectorHex(t, join.RecipientSeed)))
	if err != nil {
		t.Fatal(err)
	}
	want := [32]byte(vectorHex(t, v.EpochKey))
	open := func(raw []byte) WrapHeader {
		t.Helper()
		w, err := ParseWrapJSON(raw)
		if err != nil {
			t.Fatal(err)
		}
		h, err := w.Header()
		if err != nil || h.MembershipRevision != "2" {
			t.Fatalf("join revision %q: %v", h.MembershipRevision, err)
		}
		if got, err := w.Open(h, recipient, root); err != nil || got != want {
			t.Fatalf("open %s epoch %s: %v", h.Page, h.Epoch, err)
		}
		return h
	}
	if open(v.ForwardWrap).Epoch != "63" {
		t.Fatal("wrong prior epoch")
	}
	lists := join.WrapLists
	if len(lists) != 2 || len(lists[0]) != 512 || len(lists[1]) != 64 {
		t.Fatal("expected two lists of 512 and 64 wraps")
	}
	pages := map[string]uint64{}
	var prior string
	for _, list := range lists {
		for _, raw := range list {
			h := open([]byte(raw))
			epoch, err := parseDecimal(h.Epoch, false)
			if err != nil || epoch > 64 || epoch != pages[h.Page]+1 || h.Page < prior || h.RecipientKind != "member" || h.RecipientID != "00000000-0000-4000-8000-000000000051" {
				t.Fatalf("unexpected wrap order or recipient on %s epoch %s", h.Page, h.Epoch)
			}
			prior = h.Page
			pages[h.Page] = epoch
		}
	}
	if len(pages) != 9 {
		t.Fatalf("expected nine pages, got %d", len(pages))
	}
}

func TestLinkSeedRetainedUntilLinkIdentityAndKeyChange(t *testing.T) {
	v, _, h, _ := authorityFixture(t)
	root, seed := [32]byte(vectorHex(t, v.Public)), [32]byte(vectorHex(t, v.Seed))
	epoch := [32]byte(vectorHex(t, v.EpochKey))
	linkSeed := [32]byte(vectorHex(t, v.LinkSeed))
	derive := func(seed [32]byte, id string) *LinkKeys {
		t.Helper()
		k, err := DeriveLinkKeys(seed, v.Space, id)
		if err != nil {
			t.Fatal(err)
		}
		return k
	}
	keys := derive(linkSeed, v.LinkID)
	h.RecipientKind, h.RecipientID, h.RecipientKey, h.Epoch = "link", v.LinkID, keys.Recipient().PublicKey(), "2"
	w, err := SealWrap(h, epoch, seed)
	if err != nil {
		t.Fatal(err)
	}
	retained := derive(linkSeed, v.LinkID)
	if got, err := w.Open(h, retained.Recipient(), root); err != nil || got != epoch {
		t.Fatalf("retained link: %v", err)
	}
	reset := derive([32]byte{7}, v.Page)
	h.RecipientID, h.RecipientKey, h.Epoch = v.Page, reset.Recipient().PublicKey(), "3"
	w, err = SealWrap(h, epoch, seed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Open(h, retained.Recipient(), root); err == nil {
		t.Fatal("prior link opened reset wrap")
	}
	if got, err := w.Open(h, reset.Recipient(), root); err != nil || got != epoch {
		t.Fatalf("reset link: %v", err)
	}
	cert := Certificate{Space: v.Space, IssuerKind: "link", IssuerID: v.LinkID, DeviceID: v.Device, SigningKey: root, EncryptionKey: [32]byte(vectorHex(t, v.RecipientSeed)), MembershipRevision: "2", ExpiresAt: 100}
	input, err := cert.Encode()
	if err != nil {
		t.Fatal(err)
	}
	sig, err := retained.Certify(cert)
	pub := keys.SigningPublic()
	if err != nil || !VerifySignature(pub[:], input, sig[:]) {
		t.Fatalf("retained certificate: %v", err)
	}
	if _, err := reset.Certify(cert); err == nil {
		t.Fatal("new link certified former identity")
	}
}

func TestUnrelatedOwnerAppendWindow(t *testing.T) {
	a := Authority{Head: StatementHead{Revision: 300}, PageHead: StatementHead{Revision: 42}}
	if !a.UnrelatedSince(44) || a.UnrelatedSince(43) || a.UnrelatedSince(301) || a.UnrelatedSince(0) {
		t.Fatal("invalid owner append window")
	}
	a.PageHead.Revision = 290
	if a.UnrelatedSince(289) || !a.UnrelatedSince(290) {
		t.Fatal("skipped a relevant change")
	}
}

func TestPageHeadAndCitationMatchTheSharedVectors(t *testing.T) {
	var v struct {
		Statements []struct {
			Operation, Payload string
			Page               *string
		}
		Citations []struct {
			Name, Cited    string
			Head, PageHead uint64 `json:",string"`
		}
	}
	readVector(t, "page-head-v1.json", &v)
	if len(v.Statements) < 14 || len(v.Citations) < 4 {
		t.Fatal("missing cases")
	}
	for _, s := range v.Statements {
		payload, err := DecodeStatementPayload(s.Operation, []byte(s.Payload))
		if err != nil {
			t.Fatal(s.Operation, err)
		}
		want := ""
		if s.Page != nil {
			want = *s.Page
		}
		if got := statementPage(payload); got != want {
			t.Errorf("%s is confined to %q", s.Operation, got)
		}
	}
	for _, c := range v.Citations {
		a := Authority{Head: StatementHead{Revision: c.Head}, PageHead: StatementHead{Revision: c.PageHead}}
		if got := a.Citation().Revision; got != c.Cited {
			t.Errorf("%s: cited %s", c.Name, got)
		}
	}
}
