package remoteprotocol

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestEnrollmentTranscriptMatchesNativeVector(t *testing.T) {
	data, err := os.ReadFile("../../../extensions/tmt-remote/rust/tmt-remote/tests/fixtures/mac-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vector struct{ Enrollment string }
	if err := json.Unmarshal(data, &vector); err != nil {
		t.Fatal(err)
	}
	offer := Enrollment{
		MachineID: "00000000-0000-4000-8000-000000000002",
		WindowID:  "00000000-0000-4000-8000-000000000003",
		OfferID:   "00000000-0000-4000-8000-000000000007",
		Kind:      "addon", Origin: "chrome-extension://" + strings.Repeat("p", 32), Name: "Pilot 🚀 e\u0301",
	}
	for i := range offer.ServerChallenge {
		offer.ServerChallenge[i], offer.ClientNonce[i] = byte(i), byte(i+16)
	}
	for i := range offer.PublicKey {
		offer.PublicKey[i] = byte(i)
	}
	canonical, err := offer.CanonicalBytes()
	if err != nil || hex.EncodeToString(canonical) != vector.Enrollment {
		t.Fatalf("enrollment transcript = %x, %v", canonical, err)
	}
	offer.Kind = "browser"
	if _, err := offer.CanonicalBytes(); err == nil {
		t.Fatal("browser enrollment accepted an add-on origin")
	}
	offer.Origin = "http://127.0.0.1:00080"
	if _, err := offer.CanonicalBytes(); err == nil {
		t.Fatal("accepted a noncanonical loopback origin")
	}
	offer.Origin = "http://127.0.0.1:80"
	if _, err := offer.CanonicalBytes(); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteBinaryTextRejectsAlternateEncodings(t *testing.T) {
	var code [16]byte
	want := PairingCodeText(code)
	if got, err := ParsePairingCode(want); err != nil || got != code {
		t.Fatalf("round trip = %x, %v", got, err)
	}
	flat := strings.ReplaceAll(want, "-", "")
	for _, text := range []string{strings.ToLower(flat), flat[:25] + "B", flat + "=", "\t" + flat} {
		if _, err := ParsePairingCode(text); err == nil {
			t.Errorf("accepted %q", text)
		}
	}
	for _, text := range []string{"AB", "AA==", "A\nA"} {
		if _, err := DecodeBinary(text, 1); err == nil {
			t.Errorf("accepted %q", text)
		}
	}
	if got, err := DecodeBinary("AA", 1); err != nil || len(got) != 1 || got[0] != 0 {
		t.Fatalf("strict base64url = %x, %v", got, err)
	}
}
