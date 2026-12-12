package remoteprotocol

import (
	"bytes"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
)

// MetadataBytes is the envelope metadata budget added to the encoded payload
// bound when a signed message body is admitted.
const MetadataBytes = 8 * 1024

// SignedMessage is one strictly decoded request or control envelope. Syntax
// grants no authority: every caller still verifies the device and its grant.
type SignedMessage struct {
	envelope Envelope
	// Input is the strict JSON value of Payload, admitted with unique object
	// members at every depth.
	Input     jsontext.Value
	Signature [64]byte
	signing   []byte
}

type messageWire struct {
	Version       uint64          `json:"version"`
	Profile       string          `json:"profile"`
	Kind          string          `json:"kind"`
	ID            string          `json:"id"`
	CorrelationID *jsontext.Value `json:"correlationId"`
	MachineID     string          `json:"machineId"`
	WindowID      string          `json:"windowId"`
	ClientID      string          `json:"clientId"`
	SessionID     string          `json:"sessionId"`
	Sequence      string          `json:"sequence"`
	TimestampMs   uint64          `json:"timestampMs"`
	Origin        string          `json:"origin"`
	Operation     string          `json:"operation"`
	Payload       string          `json:"payload"`
	Signature     string          `json:"signature"`
}

// DecodeSignedMessage admits a request or control envelope whose decoded
// payload is at most payloadLimit bytes.
func DecodeSignedMessage(body []byte, payloadLimit int) (SignedMessage, bool) {
	message, ok := DecodeAnySignedMessage(body, payloadLimit)
	if !ok || (message.envelope.Kind != "request" && message.envelope.Kind != "control") {
		return SignedMessage{}, false
	}
	return message, true
}

// DecodeAnySignedMessage is the shared signed-envelope parser for every
// direction; callers own the direction and signature checks.
func DecodeAnySignedMessage(body []byte, payloadLimit int) (SignedMessage, bool) {
	encodedLimit := encodedBound(payloadLimit)
	if payloadLimit < 0 || len(body) > encodedLimit+MetadataBytes {
		return SignedMessage{}, false
	}
	var wire messageWire
	if json.Unmarshal(body, &wire, json.RejectUnknownMembers(true)) != nil || !allMembers(body) {
		return SignedMessage{}, false
	}
	if wire.Version != 1 || wire.Profile != profile || len(wire.Payload) > encodedLimit {
		return SignedMessage{}, false
	}
	var correlation *string
	if wire.CorrelationID != nil && wire.CorrelationID.Kind() != 'n' {
		var text string
		if wire.CorrelationID.Kind() != '"' || json.Unmarshal(*wire.CorrelationID, &text) != nil {
			return SignedMessage{}, false
		}
		correlation = &text
	}
	payload, ok := decodeBase64URL(wire.Payload)
	if !ok || len(payload) > payloadLimit {
		return SignedMessage{}, false
	}
	input, ok := StrictJSON(payload)
	if !ok {
		return SignedMessage{}, false
	}
	signature, err := DecodeBinary(wire.Signature, 64)
	if err != nil {
		return SignedMessage{}, false
	}
	message := SignedMessage{
		envelope: Envelope{
			Kind: wire.Kind, ID: wire.ID, CorrelationID: correlation, MachineID: wire.MachineID,
			WindowID: wire.WindowID, ClientID: wire.ClientID, SessionID: wire.SessionID,
			Sequence: wire.Sequence, TimestampMs: wire.TimestampMs, Origin: wire.Origin,
			Operation: wire.Operation, Payload: payload,
		},
		Input:     input,
		Signature: [64]byte(signature),
	}
	if message.signing, err = message.envelope.CanonicalBytes(); err != nil {
		return SignedMessage{}, false
	}
	return message, true
}

// Envelope returns the admitted envelope; its payload is the exact decoded bytes.
func (message SignedMessage) Envelope() Envelope { return message.envelope }

// SigningBytes returns the canonical framing the signature covers, built once
// at decode.
func (message SignedMessage) SigningBytes() []byte { return message.signing }

// Within reports whether decoding the same bodyLen bytes at payloadLimit
// would also admit this message, so one decode serves a narrower route.
func (message SignedMessage) Within(bodyLen, payloadLimit int) bool {
	return bodyLen <= encodedBound(payloadLimit)+MetadataBytes && len(message.envelope.Payload) <= payloadLimit
}

// StrictJSON admits exactly one JSON value with valid UTF-8 and unique object
// members at every depth. Admission only: signatures cover the original bytes.
func StrictJSON(payload []byte) (jsontext.Value, bool) {
	value := jsontext.Value(bytes.Clone(payload))
	if !value.IsValid() {
		return nil, false
	}
	return value, true
}

// allMembers requires every wire member, including a null correlationId:
// json.Unmarshal alone leaves an absent member at its zero value.
func allMembers(body []byte) bool {
	var members map[string]jsontext.Value
	if json.Unmarshal(body, &members) != nil {
		return false
	}
	for _, name := range []string{"version", "profile", "kind", "id", "correlationId", "machineId", "windowId",
		"clientId", "sessionId", "sequence", "timestampMs", "origin", "operation", "payload", "signature"} {
		if _, ok := members[name]; !ok {
			return false
		}
	}
	return len(members) == 15
}

func encodedBound(payloadLimit int) int {
	return 4 * ((payloadLimit + 2) / 3)
}

func decodeBase64URL(text string) ([]byte, bool) {
	encoding := base64.RawURLEncoding.Strict()
	decoded, err := encoding.DecodeString(text)
	if err != nil || encoding.EncodeToString(decoded) != text {
		return nil, false
	}
	return decoded, true
}

// EncodeBase64URL is the unpadded RFC 4648 base64url form every v1 field uses.
func EncodeBase64URL(data []byte) string {
	return base64.RawURLEncoding.EncodeToString(data)
}
