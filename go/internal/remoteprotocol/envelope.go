package remoteprotocol

import (
	"crypto/sha256"
	"strconv"
	"unicode/utf8"
)

const maxTimestamp = 9_007_199_254_740_991

// Envelope is a decoded v1 message. Its payload is consumed as exact bytes.
type Envelope struct {
	Kind          string
	ID            string
	CorrelationID *string
	MachineID     string
	WindowID      string
	ClientID      string
	SessionID     string
	Sequence      string
	TimestampMs   uint64
	Origin        string
	Operation     string
	Payload       []byte
}

func (message Envelope) fields() ([][]byte, error) {
	for _, id := range []string{message.ID, message.MachineID, message.WindowID, message.ClientID} {
		if !remoteID(id) {
			return nil, errInvalidBytes
		}
	}
	correlation := ""
	switch message.Kind {
	case "response":
		if message.CorrelationID == nil || !remoteID(*message.CorrelationID) {
			return nil, errInvalidBytes
		}
		correlation = *message.CorrelationID
	case "request", "control":
		if message.CorrelationID != nil {
			return nil, errInvalidBytes
		}
	default:
		return nil, errInvalidBytes
	}
	sequence, err := strconv.ParseUint(message.Sequence, 10, 64)
	if err != nil || message.Sequence != strconv.FormatUint(sequence, 10) ||
		message.TimestampMs > maxTimestamp || message.Operation == "" || !utf8.ValidString(message.Operation) {
		return nil, errInvalidBytes
	}
	if message.Origin != "cli" && !addonOrigin(message.Origin) && !doorOrigin(message.Origin) {
		return nil, errInvalidBytes
	}
	if !validSession(message.Kind, message.Operation, message.SessionID, sequence) {
		return nil, errInvalidBytes
	}
	return [][]byte{[]byte("tmt-message-v1"), []byte("1"), []byte(profile), []byte(message.Kind),
		[]byte(message.ID), []byte(correlation), []byte(message.MachineID), []byte(message.WindowID), []byte(message.ClientID),
		[]byte(message.SessionID), []byte(message.Sequence), strconv.AppendUint(nil, message.TimestampMs, 10), []byte(message.Origin),
		[]byte(message.Operation)}, nil
}

func validSession(kind, operation, session string, sequence uint64) bool {
	if kind == "control" {
		switch operation {
		case "session.open":
			return session == "new" && sequence == 0
		case "subscribe", "ack":
		default:
			return false
		}
	}
	if kind == "response" && operation == "session.open" && session == "new" {
		return sequence == 1
	}
	return remoteID(session) && sequence > 0
}

// CanonicalHeader returns the signed fields preceding the payload digest.
func (message Envelope) CanonicalHeader() ([]byte, error) {
	fields, err := message.fields()
	if err != nil {
		return nil, err
	}
	return frame(fields...)
}

// CanonicalBytes returns the ordinary Ed25519 input. The payload is hashed
// once as a field and the resulting envelope is not prehashed.
func (message Envelope) CanonicalBytes() ([]byte, error) {
	fields, err := message.fields()
	if err != nil {
		return nil, err
	}
	digest := sha256.Sum256(message.Payload)
	return frame(append(fields, digest[:])...)
}
