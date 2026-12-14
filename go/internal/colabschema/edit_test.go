package colabschema

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"reflect"
	"slices"
	"testing"
)

func TestWorkEdits(t *testing.T) {
	var v struct {
		Cases []struct {
			Name, Action                          string
			Document, Body, Attribution, Expected fieldsMap
			Valid                                 bool
			Children                              []any
		}
	}
	readVector(t, "work-v2.json", &v)
	if len(v.Cases) != 43 {
		t.Fatal(len(v.Cases))
	}
	for _, row := range v.Cases {
		t.Run(row.Name, func(t *testing.T) {
			next := row.Document
			var err error
			if row.Action != "" {
				next, err = applyWork(next, row.Action, row.Body, row.Attribution)
			}
			children, check := WorkChildren(next)
			if (err == nil && check == nil) != row.Valid || row.Expected != nil && !reflect.DeepEqual(next, row.Expected) || row.Children != nil && !reflect.DeepEqual(children, row.Children) {
				t.Fatalf("valid=%v got %v %v %v", row.Valid, next, err, check)
			}
		})
	}
}

func TestBlockTextMerge(t *testing.T) {
	type result struct {
		Merged  string
		Dropped []Hunk
	}
	type row struct {
		Name, Base, Remote, Local string
		Hunks                     []Hunk
		result
		Results map[string]result
	}
	var v struct{ Hunks, Merges, MergesBoth, Cases []row }
	readVector(t, "block-text-merge-v1.json", &v)
	readVector(t, "block-text-merge-generated-v1.json", &v)
	if len(v.Hunks) != 11 || len(v.Merges) != 15 || len(v.MergesBoth) != 10 || len(v.Cases) != 500 {
		t.Fatal("merge vector counts")
	}
	for _, r := range v.Hunks {
		if !reflect.DeepEqual(TextHunks(r.Base, r.Local), r.Hunks) {
			t.Fatal(r.Name)
		}
	}
	check := func(r row, both bool, want result) {
		got, dropped := MergeText(r.Base, r.Remote, r.Local, both)
		if got != want.Merged || !reflect.DeepEqual(dropped, want.Dropped) {
			t.Fatalf("%s %q: %q %v want %v", r.Name, r.Base, got, dropped, want)
		}
	}
	for _, r := range v.Merges {
		check(r, false, r.result)
	}
	for _, r := range v.MergesBoth {
		check(r, true, r.result)
	}
	for _, r := range v.Cases {
		check(r, false, r.Results["remote"])
		check(r, true, r.Results["both"])
	}
}

func TestBlockAttachments(t *testing.T) {
	var v struct {
		Descriptor colabmodel.AttachmentDescriptor
		Cases      []struct {
			Name, Source         string
			SetSource            *string
			Before, Next         fieldsMap
			Current, Set, Remove []string
			Expect               struct {
				List    []string
				Refused string
			}
		}
		Kept []struct {
			Name, Source    string
			Blocks          fieldsMap
			Current, Expect []string
		}
	}
	readVector(t, "block-attachments-v1.json", &v)
	v.Descriptor.Signature = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 64))
	if len(v.Cases) != 39 || len(v.Kept) != 16 {
		t.Fatal("attachment vectors")
	}
	descriptors := func(ids []string, source string) []colabmodel.AttachmentDescriptor {
		var out []colabmodel.AttachmentDescriptor
		for _, id := range ids {
			d := v.Descriptor
			d.AttachmentID = id
			d.Source.SourceDigest = fmt.Sprintf("%x", sha256.Sum256([]byte(source)))
			out = append(out, d)
		}
		return out
	}
	for _, r := range v.Cases {
		source := r.Source
		if r.SetSource != nil {
			source = *r.SetSource
		}
		change := colabmodel.DocumentAttachmentChange{Set: descriptors(r.Set, source), Remove: r.Remove}
		after, err := admitAttachments(r.Before, r.Next, descriptors(r.Current, r.Source), change, r.Source)
		refusal := ""
		if err == ErrAttachment {
			refusal = "attachment"
		} else if err != nil {
			refusal = "invalid"
		}
		var ids []string
		if after != nil {
			ids = []string{}
			for _, d := range after {
				ids = append(ids, d.AttachmentID)
			}
		}
		if refusal != r.Expect.Refused || !reflect.DeepEqual(ids, r.Expect.List) {
			t.Errorf("%s: got %s %v want %v", r.Name, refusal, ids, r.Expect)
		}
	}
	for _, r := range v.Kept {
		if !slices.Equal(KeptAttachments(r.Blocks, r.Source, r.Current), r.Expect) {
			t.Error(r.Name)
		}
	}
}
