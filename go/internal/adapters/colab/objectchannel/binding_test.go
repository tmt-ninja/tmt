package objectchannel

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"strings"
	"testing"

	model "github.com/tmt-ninja/tmt/go/internal/colabmodel"
	wire "github.com/tmt-ninja/tmt/go/internal/extobjects"
)

const transferID = "11111111-1111-4111-8111-111111111111"

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type vector struct {
	u         Upload
	raw       []byte
	selector  model.AttachmentSelector
	epoch     string
	key       Asset
	plaintext []byte
}

func vectors(t *testing.T) []vector {
	t.Helper()
	raw, err := os.ReadFile("../../../../../extensions/tmt-colab/contracts/vectors/attachment-v1.json")
	check(t, err)
	var corpus struct {
		Secret, PublicKey, Plaintext string
		Cases                        []struct{ Name, Input, Payload string }
		ChannelPolicies              []struct {
			Name, Upload, Read, PeerEpoch string
			Reference                     json.RawMessage
		}
	}
	check(t, json.Unmarshal(raw, &corpus))
	decode := func(s string) []byte { b, err := base64.RawURLEncoding.DecodeString(s); check(t, err); return b }
	var results []vector
	for _, policy := range corpus.ChannelPolicies {
		for _, row := range corpus.Cases {
			if row.Name != policy.Name+"-asset" {
				continue
			}
			d, err := model.ParseAttachmentDescriptor([]byte(row.Input))
			check(t, err)
			u, err := Freeze(d, "v1:"+strings.Repeat("ab", 32), transferID)
			check(t, err)
			if !bytes.Equal(u.begin.Policy.Bytes(), []byte(policy.Upload)) || u.status().Policy != u.begin.Policy {
				t.Fatal("upload or recovery policy differs", policy.Name)
			}
			sel, err := model.ParseAttachmentSelector(policy.Reference)
			check(t, err)
			obj, err := readObject(d, policy.PeerEpoch, sel)
			check(t, err)
			if string(obj.Policy.Bytes()) != policy.Read {
				t.Fatal("read policy differs", policy.Name)
			}
			key := Asset{Context: d.Context(), Secret: [32]byte(decode(corpus.Secret)), Public: [32]byte(decode(corpus.PublicKey))}
			results = append(results, vector{u, decode(row.Payload), sel, policy.PeerEpoch, key, decode(corpus.Plaintext)})
		}
	}
	if len(results) != 2 {
		t.Fatal("missing document/message cases")
	}
	return results
}

func TestFrozenPolicy(t *testing.T) {
	for _, v := range vectors(t) {
		plain, err := v.u.descriptor.Open(v.raw, v.key.Context, v.key.Secret, v.key.Public)
		check(t, err)
		if !bytes.Equal(v.plaintext, plain) {
			t.Fatal("asset mismatch")
		}
		changed := v.u.begin
		changed.PayloadSHA256[0] ^= 1
		if _, err := v.u.input(changed); err == nil {
			t.Fatal("changed digest accepted")
		}
		chunk, err := wire.NewChunk(v.raw)
		check(t, err)
		input, err := v.u.input(wire.PartInput{TransferID: changed.TransferID, Bytes: chunk})
		check(t, err)
		if input != (wire.PartAdmit{TransferID: changed.TransferID, Length: uint32(len(v.raw)), Retained: v.u.retained()}) {
			t.Fatal("part did not retain original")
		}
	}
}
