package colabmodel

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	jsonv2 "encoding/json/v2"
)

type attachmentVector struct {
	Secret, PublicKey, Plaintext string
	Cases                        []attachmentCase
}

type attachmentCase struct {
	Name, Operation, Input, Canonical, InputBytes, Hash string
	Descriptor, Payload, Secret, PublicKey              string
	Admit                                               bool
	Context                                             map[string]string
}

func TestColabAttachmentsMatchCanonicalWireAndExactAssets(t *testing.T) {
	var vectors attachmentVector
	readVector(t, "attachment-v1.json", &vectors)
	rows := 0
	for _, c := range vectors.Cases {
		if c.Operation == "document" || c.Operation == "comment" {
			continue // These rows exercise the page and discussion projections.
		}
		rows++
		t.Run(c.Name, func(t *testing.T) {
			err := checkAttachmentVector(t, vectors, c)
			if (err == nil) != c.Admit {
				t.Fatalf("admitted = %t (%v); want %t", err == nil, err, c.Admit)
			}
		})
	}
	if rows == 0 {
		t.Fatal("attachment oracle has no model rows")
	}
}

func checkAttachmentVector(t *testing.T, v attachmentVector, c attachmentCase) error {
	t.Helper()
	raw := []byte(c.Input)
	switch c.Operation {
	case "descriptor":
		d, err := ParseAttachmentDescriptor(raw)
		if err != nil {
			return err
		}
		checkAttachmentWire(t, d.JSON, c.Canonical)
		checkAttachmentHashInput(t, d.Input, d.Hash, c)
	case "manifest":
		m, err := ParseAttachmentManifest(raw)
		if err != nil {
			return err
		}
		if c.InputBytes != "" {
			checkAttachmentHashInput(t, m.Input, m.Hash, c)
		}
	case "publication":
		p, err := ParseAttachmentPublication(raw)
		if err != nil {
			return err
		}
		checkAttachmentWire(t, func() ([]byte, error) { return jsonv2.Marshal(p) }, c.Canonical)
	case "publication-binding":
		p, err := ParseAttachmentPublication(raw)
		if err != nil {
			return err
		}
		d, err := ParseAttachmentDescriptor([]byte(c.Descriptor))
		if err != nil {
			return err
		}
		return p.Matches(d)
	case "selector":
		r, err := ParseAttachmentSelector(raw)
		if err != nil {
			return err
		}
		checkAttachmentWire(t, r.JSON, c.Canonical)
	case "open":
		d, err := ParseAttachmentDescriptor(raw)
		if err != nil {
			return err
		}
		ctx := d.Context()
		for name, value := range c.Context {
			switch name {
			case "space":
				ctx.Space = value
			case "page":
				ctx.Page = value
			case "epoch":
				ctx.Epoch = value
			case "authorDevice":
				ctx.AuthorDevice = value
			case "membershipRevision":
				ctx.MembershipRevision = value
			default:
				t.Fatalf("unknown context field %q", name)
			}
		}
		secret, key := v.Secret, v.PublicKey
		if c.Secret != "" {
			secret = c.Secret
		}
		if c.PublicKey != "" {
			key = c.PublicKey
		}
		plain, err := d.Open(attachmentVectorBytes(t, c.Payload), ctx,
			[32]byte(attachmentVectorBytes(t, secret)), [32]byte(attachmentVectorBytes(t, key)))
		if err != nil {
			return err
		}
		if !bytes.Equal(plain, attachmentVectorBytes(t, v.Plaintext)) {
			t.Fatal("decrypted attachment bytes differ from the oracle")
		}
	default:
		t.Fatalf("unknown attachment operation %q", c.Operation)
	}
	return nil
}

func attachmentVectorBytes(t *testing.T, value string) []byte {
	t.Helper()
	data, err := decodeBinary(value, AttachmentPayloadBytes)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func checkAttachmentWire(t *testing.T, encode func() ([]byte, error), want string) {
	t.Helper()
	raw, err := encode()
	if err != nil || string(raw) != want {
		t.Fatalf("wire = %s, %v; want %s", raw, err, want)
	}
}

func checkAttachmentHashInput(t *testing.T, encode func() ([]byte, error), hash func() ([32]byte, error), c attachmentCase) {
	t.Helper()
	raw, err := encode()
	if err != nil || !bytes.Equal(raw, attachmentVectorBytes(t, c.InputBytes)) {
		t.Fatalf("canonical LP input mismatch: %v", err)
	}
	sum, err := hash()
	if err != nil || hex.EncodeToString(sum[:]) != c.Hash {
		t.Fatalf("hash = %x, %v; want %s", sum, err, c.Hash)
	}
}

func TestColabDocumentAttachmentChangeMatchesSharedOracle(t *testing.T) {
	var vectors struct {
		Source      string
		Descriptors map[string]json.RawMessage
		Cases       []struct {
			Name            string
			Current, Result json.RawMessage
			Set, Remove     []string
		}
	}
	readVector(t, "attachment-change-v1.json", &vectors)
	descriptors := make(map[string]AttachmentDescriptor)
	for name, raw := range vectors.Descriptors {
		d, err := ParseAttachmentDescriptor(raw)
		if err != nil {
			t.Fatalf("descriptor %s: %v", name, err)
		}
		descriptors[name] = d
	}
	source := sha256.Sum256([]byte(vectors.Source))
	for _, c := range vectors.Cases {
		t.Run(c.Name, func(t *testing.T) {
			var current []AttachmentDescriptor
			var names []string
			if err := json.Unmarshal(c.Current, &names); err == nil {
				for _, name := range names {
					current = append(current, descriptors[name])
				}
			} else {
				var count struct{ Generated int }
				if err := json.Unmarshal(c.Current, &count); err != nil || count.Generated <= 0 {
					t.Fatalf("invalid current list %s: %v", c.Current, err)
				}
				for i := range count.Generated {
					n := 0x1000 + i
					d := descriptors["a"]
					d.AttachmentID = fmt.Sprintf("00000000-0000-4000-8000-%012x", n)
					d.ObjectID = hex.EncodeToString(bytes.Repeat([]byte{byte(n)}, 32))
					d.Filename = fmt.Sprintf("file-%d.bin", n)
					current = append(current, d)
				}
			}
			change := DocumentAttachmentChange{Remove: c.Remove}
			for _, name := range c.Set {
				change.Set = append(change.Set, descriptors[name])
			}
			err := change.Validate(source)
			var after []AttachmentDescriptor
			if err == nil {
				after, err = change.Apply(current)
			}
			if string(c.Result) == `"refused"` {
				if err == nil {
					t.Fatal("admitted rejected change")
				}
				return
			}
			var want []string
			if fixtureErr := json.Unmarshal(c.Result, &want); fixtureErr != nil {
				t.Fatal(fixtureErr)
			}
			got := make([]string, 0, len(after))
			for _, d := range after {
				got = append(got, d.AttachmentID)
			}
			if err != nil || !slices.Equal(got, want) {
				t.Fatalf("result = %v, %v; want %v", got, err, want)
			}
		})
	}
}

func TestDocumentAttachmentChangeWireBounds(t *testing.T) {
	for _, raw := range []string{
		`{"set":[],"remove":[],"extra":1}`,
		`{"remove":"00000000-0000-4000-8000-000000000001"}`,
		`{"set":{"kind":"document"}}`,
	} {
		if _, err := ParseDocumentAttachmentChange([]byte(raw)); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	var change DocumentAttachmentChange
	for i := range 129 {
		change.Remove = append(change.Remove, fmt.Sprintf("00000000-0000-4000-8000-%012x", i))
	}
	for _, n := range []int{129, 128, 0} {
		change.Remove = change.Remove[:n]
		raw, err := jsonv2.Marshal(change)
		if err != nil {
			t.Fatal(err)
		}
		got, err := ParseDocumentAttachmentChange(raw)
		if n == 129 {
			if err == nil {
				t.Fatal("accepted 129 removals")
			}
			continue
		}
		if err != nil || len(got.Set) != 0 || !slices.Equal(got.Remove, change.Remove) {
			t.Fatalf("%d removals: %v", n, err)
		}
		if n == 0 && string(raw) != "{}" {
			t.Fatalf("empty change = %s", raw)
		}
	}
}
