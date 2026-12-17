package remoteprotocol

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"strings"
	"testing"
)

func TestRemoteCandidateBindsOfferOriginAndProofDomains(t *testing.T) {
	offer := ActiveOffer{
		MachineID: "00000000-0000-4000-8000-000000000002", WindowID: "00000000-0000-4000-8000-000000000003",
		OfferID: "00000000-0000-4000-8000-000000000007", DoorOrigin: "http://127.0.0.1:54321",
	}
	origin := offer.DoorOrigin
	private := ed25519.NewKeyFromSeed(signatureFixtureHex(t, vectorSeed))
	enrollment := Enrollment{
		MachineID: offer.MachineID, WindowID: offer.WindowID, OfferID: offer.OfferID, ServerChallenge: offer.Challenge,
		Kind: "browser", Origin: origin, Name: "Test Browser", PublicKey: [32]byte(private.Public().(ed25519.PublicKey)),
	}
	transcript, err := enrollment.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	code := [16]byte{1, 2, 3, 4}
	mac := EnrollmentMAC(code, transcript)
	possession, err := PossessionBytes(transcript, mac)
	if err != nil {
		t.Fatal(err)
	}
	cancellation, err := CancellationBytes(transcript, mac)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	wire := func(signed []byte) []byte {
		return fmt.Appendf(nil, `{"profile":"local-v1","machineId":%q,"windowId":%q,"offerId":%q,"serverChallenge":%q,"clientNonce":%q,"kind":%q,"origin":%q,"name":%q,"publicKey":%q,"mac":%q,"signature":%q}`,
			offer.MachineID, offer.WindowID, offer.OfferID, hex.EncodeToString(offer.Challenge[:]),
			hex.EncodeToString(enrollment.ClientNonce[:]), enrollment.Kind, enrollment.Origin, enrollment.Name,
			encode(enrollment.PublicKey[:]), encode(mac[:]), encode(ed25519.Sign(private, signed)))
	}
	body := wire(possession)
	candidate, err := ParseCandidate(body, offer, &origin)
	if err != nil || candidate.Enrollment() != enrollment ||
		!candidate.ProvesCode(code) || !candidate.ProvesPossession() || candidate.ProvesCancellation() {
		t.Fatalf("possession candidate = %v", err)
	}
	otherCode := code
	otherCode[0] ^= 1
	if candidate.ProvesCode(otherCode) {
		t.Fatal("accepted a different pairing code")
	}
	cancel, err := ParseCandidate(wire(cancellation), offer, &origin)
	if err != nil || !cancel.ProvesCode(code) || cancel.ProvesPossession() || !cancel.ProvesCancellation() {
		t.Fatalf("cancellation candidate = %v", err)
	}
	receipt := []byte("{\"test\":true}\n")
	proof, err := candidate.ReceiptProof(code, receipt)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ResponseKey(code, transcript)
	if err != nil || !VerifyServerProof(key, receipt, proof[:]) || VerifyServerProof(key, bytes.TrimSpace(receipt), proof[:]) {
		t.Fatal("receipt proof did not bind exact response bytes")
	}
	foreign := "http://127.0.0.1:54322"
	if _, err := ParseCandidate(body, offer, &foreign); err == nil {
		t.Fatal("accepted the request from another loopback origin")
	}
	otherOffer := offer
	otherOffer.Challenge[0] ^= 1
	if _, err := ParseCandidate(body, otherOffer, &origin); err == nil {
		t.Fatal("accepted a different offer challenge")
	}
	for _, data := range [][]byte{
		append([]byte(`{"name":"duplicate",`), body[1:]...),
		append([]byte(`{"unexpected":"field",`), body[1:]...),
		bytes.Replace(body, []byte(`"Test Browser"`), []byte(`"\ud800"`), 1),
		append([]byte(strings.Repeat(" ", PairBodyBytes)), body...),
	} {
		if _, err := ParseCandidate(data, offer, &origin); err == nil {
			t.Fatal("accepted malformed enrollment wire input")
		}
	}
}

const vectorSeed = "9d61b19deffd5a60ba844af492ec2cc44449c5697b326919703bac031cae7f60"

func signatureFixtureHex(t *testing.T, s string) []byte {
	t.Helper()
	data, err := hex.DecodeString(s)
	if err != nil {
		t.Fatal(err)
	}
	return data
}
