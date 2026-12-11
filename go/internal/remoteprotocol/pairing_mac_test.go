package remoteprotocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestPairingMACMatchesNativeVectors(t *testing.T) {
	file, err := os.ReadFile("../../../extensions/tmt-remote/rust/tmt-remote/tests/fixtures/mac-vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vector struct {
		Code          string
		Enrollment    string
		Receipt       string
		EnrollmentMAC string
		ResponseKey   string
		ServerProof   string
	}
	if err := json.Unmarshal(file, &vector); err != nil {
		t.Fatal(err)
	}
	decode := func(name, field string) []byte {
		t.Helper()
		bytes, err := hex.DecodeString(field)
		if err != nil || len(bytes) == 0 {
			t.Fatalf("%s vector field: %v", name, err)
		}
		return bytes
	}
	codeBytes := decode("code", vector.Code)
	if len(codeBytes) != 16 {
		t.Fatalf("code length = %d", len(codeBytes))
	}
	code := [16]byte(codeBytes)
	enrollment := decode("enrollment", vector.Enrollment)
	receipt := decode("receipt", vector.Receipt)
	if tag := EnrollmentMAC(code, enrollment); hex.EncodeToString(tag[:]) != vector.EnrollmentMAC {
		t.Fatalf("enrollment MAC = %x", tag)
	}
	key, err := ResponseKey(code, enrollment)
	if err != nil || hex.EncodeToString(key[:]) != vector.ResponseKey {
		t.Fatalf("response key = %x, %v", key, err)
	}
	tag, err := ServerProof(key, receipt)
	if err != nil || hex.EncodeToString(tag[:]) != vector.ServerProof || !VerifyServerProof(key, receipt, tag[:]) {
		t.Fatalf("server proof = %x, %v", tag, err)
	}
	if VerifyServerProof(key, receipt, tag[:sha256.Size-1]) {
		t.Fatal("accepted a truncated proof")
	}
	if VerifyServerProof(key, receipt[:len(receipt)-1], tag[:]) {
		t.Fatal("accepted changed receipt bytes")
	}
	key[0] ^= 1
	if VerifyServerProof(key, receipt, tag[:]) {
		t.Fatal("accepted proof with another response key")
	}
}
