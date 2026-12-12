package remoteprotocol

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json/v2"
	"strings"
	"testing"
)

func signedWire(t *testing.T, payload []byte) map[string]any {
	t.Helper()
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{47}, ed25519.SeedSize))
	envelope := Envelope{Kind: "request", ID: NewID(), MachineID: NewID(), WindowID: NewID(), ClientID: NewID(),
		SessionID: NewID(), Sequence: "1", TimestampMs: 1_700_000_000_000, Origin: "cli", Operation: "capabilities", Payload: payload}
	signing, err := envelope.CanonicalBytes()
	if err != nil {
		t.Fatal(err)
	}
	return map[string]any{"version": 1, "profile": "local-v1", "kind": envelope.Kind, "id": envelope.ID, "correlationId": nil,
		"machineId": envelope.MachineID, "windowId": envelope.WindowID, "clientId": envelope.ClientID, "sessionId": envelope.SessionID,
		"sequence": envelope.Sequence, "timestampMs": envelope.TimestampMs, "origin": envelope.Origin, "operation": envelope.Operation,
		"payload": EncodeBase64URL(payload), "signature": EncodeBase64URL(ed25519.Sign(key, signing))}
}

func marshal(t *testing.T, value any) []byte {
	t.Helper()
	data, err := json.Marshal(value, json.Deterministic(true))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// Native tests/admission.rs exact_payload_and_duplicate_member_admission.
func TestExactPayloadAndDuplicateMemberAdmission(t *testing.T) {
	payload := []byte(`{ "note": "exact whitespace" }`)
	wire := signedWire(t, payload)
	body := marshal(t, wire)
	message, ok := DecodeSignedMessage(body, 1024)
	if !ok || !bytes.Equal(message.Envelope().Payload, payload) {
		t.Fatalf("payload = %q, %t", message.Envelope().Payload, ok)
	}
	text := string(body)
	duplicate := strings.Replace(text, "{", `{"version":1,`, 1)
	missing := strings.Replace(text, `"correlationId":null,`, "", 1)
	for name, bad := range map[string]string{"duplicate member": duplicate, "missing correlationId": missing} {
		if _, ok := DecodeSignedMessage([]byte(bad), 1024); ok {
			t.Fatalf("%s was admitted", name)
		}
	}
	for _, bad := range []string{`{"a":1,"a":2}`, `{"nested":[{"a":1,"a":2}]}`, `{"text":"\ud800"}`, `{} {}`, "\xef\xbb\xbf{}"} {
		if _, ok := DecodeSignedMessage(marshal(t, signedWire(t, []byte(bad))), 1024); ok {
			t.Fatalf("payload %q was admitted", bad)
		}
	}
	if _, ok := DecodeSignedMessage(body, len(payload)-1); ok {
		t.Fatal("a payload over the limit was admitted")
	}
	unknown := map[string]any{"identity": "caller"}
	for key, value := range wire {
		unknown[key] = value
	}
	if _, ok := DecodeSignedMessage(marshal(t, unknown), 1024); ok {
		t.Fatal("an unknown member was admitted")
	}
	for _, kind := range []string{"response", "event"} {
		changed := map[string]any{}
		for key, value := range wire {
			changed[key] = value
		}
		changed["kind"] = kind
		if _, ok := DecodeSignedMessage(marshal(t, changed), 1024); ok {
			t.Fatalf("a %s envelope was admitted as a request", kind)
		}
	}
}

// Native tests/admission.rs strict_payload_admission_preserves_native_json_number_values.
func TestStrictPayloadAdmissionPreservesNativeJSONNumberValues(t *testing.T) {
	value, ok := StrictJSON([]byte(`{"integer":18446744073709551615,"fraction":1.5}`))
	if !ok {
		t.Fatal("refused")
	}
	var numbers struct {
		Integer  uint64  `json:"integer"`
		Fraction float64 `json:"fraction"`
	}
	if err := json.Unmarshal(value, &numbers); err != nil || numbers.Integer != 1<<64-1 || numbers.Fraction != 1.5 {
		t.Fatalf("numbers = %+v, %v", numbers, err)
	}
}

// Native admission.rs tests every_scoped_operation_has_an_explicit_class.
func TestEveryScopedOperationHasAnExplicitClass(t *testing.T) {
	seen := map[string]bool{}
	for _, operation := range Operations {
		if seen[operation.Name] {
			t.Fatalf("%s is registered twice", operation.Name)
		}
		seen[operation.Name] = true
		if found, ok := LookupOperation(operation.Name); !ok || found != operation {
			t.Fatalf("%s does not look up to itself", operation.Name)
		}
	}
	if len(Operations) != 30 {
		t.Fatalf("registered operations = %d; native admits 30", len(Operations))
	}
	for _, name := range []string{"future.operation", "requests.list", "orchestration.read", "orchestration.write",
		"forms.list", "forms.answer", "changes.cursor", "terminal.command.targets", "terminal.command.run"} {
		if _, ok := LookupOperation(name); ok {
			t.Fatalf("%s must not be admitted", name)
		}
	}
}
