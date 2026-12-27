package page

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

// A file on a message is in use in each revision, also after a later one
// dropped it. A record of an unknown kind can name a file nobody here sees.
func TestMessagesNameTheirFiles(t *testing.T) {
	raw, err := os.ReadFile(vectors + "block-attachments-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Descriptor pagemodel.AttachmentDescriptor
	}
	if err = json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	d := fixture.Descriptor
	d.Page, d.AuthorDevice, d.AttachmentID = id(1), id(2), id(80)
	d.Source.SourceDigest = d.EnvelopeHash
	d.Signature = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 64))
	if raw, err = json.Marshal(d); err != nil {
		t.Fatal(err)
	}
	var file Object
	if err = json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	messages := Object{
		"m:1": Object{"kind": "comment", "deleted": false, "attachments": []any{file}},
		"m:2": Object{"kind": "comment", "deleted": true, "attachments": []any{}},
	}
	v := &View{Own: map[string]Object{"w": {"messages": messages, "threads": Object{}, "intents": Object{}, "replies": Object{}}}}
	files := &NamedFiles{InUse: map[string]uint64{}}
	if err = files.messages(v, map[string]bool{}); err != nil {
		t.Fatal(err)
	}
	if len(files.InUse) != 1 || files.InUse[d.ObjectID] == 0 {
		t.Fatal(files.InUse, d.ObjectID)
	}
	for name, bad := range map[string]Object{
		"unknown kind": {"kind": "voice-note"},
		"unknown file": {"kind": "comment", "attachments": []any{Object{"version": 2}}},
	} {
		messages["n:1"] = bad
		if err = files.messages(v, map[string]bool{}); !errors.Is(err, ErrFilesUnknown) {
			t.Fatal(name, err)
		}
	}
}
