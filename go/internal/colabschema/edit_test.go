package colabschema

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"reflect"
	"slices"
	"strings"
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
	if len(v.Cases) != 47 {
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
	var v struct {
		Hunks, Merges, MergesBoth, Cases []row
		DiffLimit                        int
	}
	readVector(t, "block-text-merge-v1.json", &v)
	readVector(t, "block-text-merge-generated-v1.json", &v)
	if len(v.Hunks) != 11 || len(v.Merges) != 15 || len(v.MergesBoth) != 10 || len(v.Cases) != 500 {
		t.Fatal("merge vector counts")
	}
	if v.DiffLimit != 1024 || myers(nil, make([]rune, v.DiffLimit)) == nil || myers(nil, make([]rune, v.DiffLimit+1)) != nil {
		t.Fatal("diff limit differs from independent vector")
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
	overlapped := 0
	for _, r := range v.Cases {
		for _, mode := range []string{"remote", "both"} {
			got := r.Results[mode].Merged
			if r.Local == r.Base && got != r.Remote || r.Remote == r.Base && got != r.Local {
				t.Fatalf("untouched side changed %s in %s", r.Name, mode)
			}
		}
		if len(r.Results["remote"].Dropped) > 0 {
			overlapped++
		}
		check(r, false, r.Results["remote"])
		check(r, true, r.Results["both"])
	}
	if overlapped <= 50 {
		t.Fatalf("only %d overlapping cases", overlapped)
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
	if len(v.Cases) != 48 || len(v.Kept) != 20 {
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

func TestBlockHunksRebuildLocalText(t *testing.T) {
	for _, row := range [][2]string{{"kitten sitting", "sitting kitten"}, {"aaaa", "aaaaaaaa"}, {"abcabba", "cbabac"}, {"", ""}, {"same", "same"}, {"line one\nline two\n", "line two\nline one\nline three\n"}, {"世🌍界", "🌍世é界"}} {
		base := []rune(row[0])
		var rebuilt strings.Builder
		cursor := 0
		for _, h := range TextHunks(row[0], row[1]) {
			if h.From < cursor || h.To < h.From || h.To > len(base) {
				t.Fatalf("invalid hunk %+v in %q", h, row[0])
			}
			rebuilt.WriteString(string(base[cursor:h.From]))
			rebuilt.WriteString(h.Text)
			cursor = h.To
		}
		rebuilt.WriteString(string(base[cursor:]))
		if rebuilt.String() != row[1] {
			t.Errorf("%q rebuilt as %q, want %q", row[0], rebuilt.String(), row[1])
		}
	}
}

func TestBlockPositionsFitBetweenNeighboursAndAtBothEnds(t *testing.T) {
	for value, want := range map[string]bool{"V": true, "a1": true, "": false, "a0": false, "a-": false, strings.Repeat("1", 64): true, strings.Repeat("1", 65): false} {
		if validPos(value) != want {
			t.Errorf("position %q want accepted %t", value, want)
		}
	}
	insert := func(left, right string) string {
		t.Helper()
		key := between(left, right)
		if !validPos(key) || key <= left || right != "" && left != right && key >= right {
			t.Fatalf("%q between %q and %q", key, left, right)
		}
		return key
	}
	first := insert("", "")
	if first != "V" {
		t.Fatal(first)
	}
	insert(first, first)
	var before, after string
	for i := range 2048 {
		before = insert("", before)
		after = insert(after, "")
		if i == 59 && len(after) > 3 {
			t.Fatalf("early key growth %q", after)
		}
	}
	// Same deterministic neighbour sequence as blocks/pos.rs.
	keys := []string{first}
	seed := uint64(0x2545f491)
	for range 400 {
		seed = seed*6364136223846793005 + 1
		at := int(seed>>33) % (len(keys) + 1)
		var left, right string
		if at > 0 {
			left = keys[at-1]
		}
		if at < len(keys) {
			right = keys[at]
		}
		keys = slices.Insert(keys, at, insert(left, right))
	}
	if !slices.IsSorted(keys) {
		t.Fatal("position order changed")
	}
}

func TestResourceOverrides(t *testing.T) {
	key := "url:" + strings.Repeat("a", 64)
	base := fieldsMap{"html": "", "meta": fieldsMap{}}
	edit := func(body, attr fieldsMap) (fieldsMap, error) {
		body["key"] = key
		return EditContent(base, "", nil, nil, nil, fieldsMap{"kind": "resources", "action": "page.resource", "body": body, "attribution": attr}, nil)
	}
	update := fieldsMap{"op": "agentUpdate", "status": "ci-running", "title": "Agent"}
	if _, err := edit(update, nil); err == nil {
		t.Fatal("accepted unattributed update")
	}
	agent := fieldsMap{"id": "11111111-1111-4111-8111-111111111111", "name": "Dev"}
	attr := fieldsMap{"displayAgent": agent}
	apply := func(body, attr fieldsMap) fieldsMap {
		next, err := edit(body, attr)
		if err != nil {
			t.Fatalf("%v: %v", body, err)
		}
		base = next
		entries := obj(obj(obj(next["meta"])["resources"])["entries"])
		return obj(entries[key])
	}
	apply(update, attr)
	apply(fieldsMap{"op": "rename", "title": "Owner"}, nil)
	pinned := apply(fieldsMap{"op": "pin"}, nil)
	removed := apply(fieldsMap{"op": "remove"}, nil)
	if !reflect.DeepEqual(obj(pinned["status"])["agent"], agent) || obj(pinned["agentTitle"])["value"] != "Agent" || !reflect.DeepEqual(removed, fieldsMap{"title": "Owner", "pinned": true, "removed": true}) {
		t.Fatal(pinned, removed)
	}
	restored := apply(fieldsMap{"op": "restore"}, nil)
	if !reflect.DeepEqual(restored, fieldsMap{"title": "Owner", "pinned": true}) {
		t.Fatal(restored)
	}
	apply(fieldsMap{"op": "unpin"}, nil)
	apply(fieldsMap{"op": "clearTitle"}, nil)
	if has(obj(base["meta"]), "resources") {
		t.Fatal(base)
	}
}

func TestBlockCatalogAdmission(t *testing.T) {
	catalog := BlockCatalog()
	// A page may have a topic, but nobody makes one yet.
	if len(catalog)+1 != len(blockTypes) || blockTypes[blockTopic].props["owner"] == nil || InsertableBlock(blockTopic) {
		t.Fatal("duplicate block type, or one that is not in the catalog")
	}
	for _, spec := range catalog {
		admitted := blockTypes[spec.Name]
		if len(spec.Props) != len(admitted.props) {
			t.Fatalf("duplicate prop on %s", spec.Name)
		}
		for _, p := range spec.Props {
			if admitted.props[p.Name] == nil {
				t.Fatalf("missing check for %s.%s", spec.Name, p.Name)
			}
		}
	}
	// Changing an enum in the displayed catalog cannot change validation.
	catalog[0].Props[0].Values[0] = "different"
	if !validProps("paragraph", fieldsMap{"tone": "default"}) || validProps("paragraph", fieldsMap{"tone": "different"}) {
		t.Fatal("display changed admission")
	}
	for _, pair := range [][2]string{{"question", "quote"}, {"quote", "question"}, {"heading", "code"}} {
		if !canRetype(pair[0], pair[1]) {
			t.Fatal(pair)
		}
	}
	for _, pair := range [][2]string{{"question", "code"}, {"code", "question"}, {"question", "question"}, {"quote", "quote"}, {"chart", "question"}, {"unknown", "heading"}} {
		if canRetype(pair[0], pair[1]) {
			t.Fatal(pair)
		}
	}
}

func TestBlockReplaceAt(t *testing.T) {
	const current = "✓ ab ab"
	r := fieldsMap{"find": "ab", "with": "x"}
	op := fieldsMap{"replace": r}
	for _, bad := range []any{nil, "5", int64(-1), uint64(3), uint64(7), ^uint64(0)} {
		r["at"] = bad
		if _, _, err := textHunks(current, op, "a", nil, nil); err == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	delete(r, "at")
	if _, _, err := textHunks(current, op, "a", nil, nil); err == nil {
		t.Fatal("accepted ambiguous text")
	}
	r["at"] = uint64(5)
	h, b, err := textHunks(current, op, "a", nil, nil)
	if err != nil || b != 7 || !slices.Equal(h, []Hunk{{5, 7, "x"}}) {
		t.Fatal(h, b, err)
	}
}
