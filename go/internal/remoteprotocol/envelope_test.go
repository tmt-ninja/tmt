package remoteprotocol

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"
)

func TestRemoteEnvelopesMatchBrowserVectors(t *testing.T) {
	input, err := os.ReadFile("../../../extensions/tmt-remote/typescript/remote-client/test/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Envelopes []struct {
			Name   string
			Hex    string
			SHA256 string
			Input  struct {
				Kind, ID, MachineID, WindowID, ClientID, SessionID, Sequence, Origin, Operation, Payload string
				CorrelationID                                                                            *string
				TimestampMs                                                                              uint64
			}
		}
	}
	if err := json.Unmarshal(input, &vectors); err != nil || len(vectors.Envelopes) == 0 {
		t.Fatalf("invalid vectors: %v", err)
	}
	for _, vector := range vectors.Envelopes {
		t.Run(vector.Name, func(t *testing.T) {
			row := vector.Input
			payload, err := hex.DecodeString(row.Payload)
			if err != nil {
				t.Fatal(err)
			}
			envelope := Envelope{Kind: row.Kind, ID: row.ID, CorrelationID: row.CorrelationID, MachineID: row.MachineID,
				WindowID: row.WindowID, ClientID: row.ClientID, SessionID: row.SessionID, Sequence: row.Sequence,
				TimestampMs: row.TimestampMs, Origin: row.Origin, Operation: row.Operation, Payload: payload}
			got, err := envelope.CanonicalBytes()
			if err != nil || hex.EncodeToString(got) != vector.Hex {
				t.Fatalf("canonical envelope = %x, %v", got, err)
			}
			digest := sha256.Sum256(got)
			if hex.EncodeToString(digest[:]) != vector.SHA256 {
				t.Fatalf("envelope digest = %x", digest)
			}
			envelope.Sequence = "0" + envelope.Sequence
			if _, err := envelope.CanonicalBytes(); err == nil {
				t.Fatal("accepted a leading zero in the sequence")
			}
		})
	}
}
