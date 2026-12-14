package colabmodel

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestPublicationPackets(t *testing.T) {
	var v struct {
		PublicKey, SeedHex string
		Fixtures           []struct {
			Name, Packet, SignatureInputHex, JobDigest string
			SignedJob                                  json.RawMessage
		}
	}
	readVector(t, "publication-content-v1.json", &v)
	if len(v.Fixtures) != 6 {
		t.Fatal(len(v.Fixtures))
	}
	key := attachmentVectorBytes(t, v.PublicKey)
	for _, f := range v.Fixtures {
		t.Run(f.Name, func(t *testing.T) {
			j, err := ParseJob(f.SignedJob)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := j.Manifest.signatureInput()
			if err != nil || !bytes.Equal(raw, vectorHex(t, f.SignatureInputHex)) || digestText(raw) != f.JobDigest {
				t.Fatal("manifest")
			}
			packet := attachmentVectorBytes(t, f.Packet)
			objects, err := j.Verify(packet, key)
			if err != nil {
				t.Fatal(err)
			}
			signed, wire, err := SignPublication(j.Manifest, objects, [32]byte(vectorHex(t, v.SeedHex)))
			if err != nil {
				t.Fatal("re-sign", err)
			}
			// Two-entry fixtures deliberately vary whitespace and member order.
			if bytes.Equal(wire, packet) != (signed.Signature == j.Signature) {
				t.Fatal("signature failed to bind original bytes")
			}
			if _, err = signed.Verify(wire, key); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(wire, packet) {
				if _, err = j.Verify(wire, key); err == nil {
					t.Fatal("accepted reserialization")
				}
			}
			packet[0] ^= 1
			if _, err = j.Verify(packet, key); err == nil {
				t.Fatal("accepted modified packet")
			}
		})
	}
}
