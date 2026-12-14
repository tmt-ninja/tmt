package colabdecoder

import (
	"encoding/json"
	"github.com/reearth/ygo/crdt"
	"os"
	"reflect"
	"strings"
	"testing"
)

func TestContentBaselineAndEdit(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	owner, err := NewOwner(exe)
	if err != nil {
		t.Fatal(err)
	}
	initial := object{"html": "first", "meta": object{"title": "Page", "originalAuthor": "creator", "publisherAgent": "creator"}}
	baseline, err := owner.Baseline(initial, nil)
	if err != nil {
		t.Fatal(err)
	}
	batch := Batch{Namespace: "content", Baseline: baseline}
	latest := "latest-agent"
	for _, edit := range []ContentEdit{{Source: strings.Repeat("😀a", 60000), PublisherAgent: &latest}, {Source: "latest"}, {Source: "latest"}} {
		updates, next, err := owner.PrepareContent(batch, initial, edit, nil)
		if err != nil {
			t.Fatal(err)
		}
		if (len(updates) == 0) != reflect.DeepEqual(initial, next) {
			t.Fatal("wrong noop")
		}
		batch.Updates = append(batch.Updates, updates...)
		reply, err := owner.Decode(batch, nil)
		if err != nil || !reflect.DeepEqual(reply.Projection, next) || asObject(next["meta"])["originalAuthor"] != "creator" {
			t.Fatal("replay", err)
		}
		initial = next
	}
	if has(asObject(initial["meta"]), "publisherAgent") {
		t.Fatal("publisher retained")
	}
}

func TestContentHistoryRebuildKeepsPendingForeignStructsAndDeleteSetsMergeOnly(t *testing.T) {
	rows := nativeRows(t)
	source, err := readRequest(stringsReader(rows["source: decode baseline and three updates"].Frame))
	if err != nil {
		t.Fatal(err)
	}
	owner, err := NewOwner(newChildFixture(t, "").program)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct{ name, html string }{{"source: rebuild keeps pending structs raw", "ello! world"}, {"delete-only: rebuild keeps the delete set raw", "ello"}} {
		req, err := readRequest(stringsReader(rows[row.name].Frame))
		if err != nil {
			t.Fatal(err)
		}
		rebuilt, err := owner.RebuildContent(req.Updates, nil)
		if err != nil {
			t.Fatal(err)
		}
		assertGone(t, rebuilt.ChildPID)
		merged, err := owner.Merge("content", req.Updates, nil)
		if err != nil || rebuilt.Projection != pendingProjection || base64URL(rebuilt.Merged) != rows[row.name].Merged || !reflect.DeepEqual(rebuilt.Merged, merged) {
			t.Fatalf("%s: %v", row.name, err)
		}
		decoded, err := owner.Decode(Batch{Namespace: "content", Baseline: source.Baseline, Updates: [][]byte{merged}}, nil)
		if err != nil || asObject(decoded.Projection)["html"] != row.html {
			t.Fatalf("%s: %v %v", row.name, decoded.Projection, err)
		}
		assertGone(t, decoded.ChildPID)
	}
}

func TestBlocksPageMetadata(t *testing.T) {
	var v struct {
		Cases []struct {
			Name, HTML, BlocksRoot string
			Meta                   object
			Valid                  bool
		}
	}
	file, err := os.Open("../../../../extensions/tmt-colab/contracts/vectors/blocks-page-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	decoder := json.NewDecoder(file)
	decoder.UseNumber()
	if err = decoder.Decode(&v); err != nil {
		t.Fatal(err)
	}
	if len(v.Cases) != 54 {
		t.Fatal(len(v.Cases))
	}
	for _, r := range v.Cases {
		d := crdt.New(crdt.WithGC(false))
		declare(d, "content")
		d.Transact(func(tx *crdt.Transaction) {
			if r.HTML != "" {
				tx.GetText("html").Insert(tx, 0, r.HTML, nil)
			}
			meta := tx.GetMap("meta")
			meta.Set(tx, "title", "Page")
			for k, val := range r.Meta {
				value, ok := anyFromJSON(val)
				if !ok {
					t.Fatal(r.Name)
				}
				meta.Set(tx, k, value)
			}
			if r.BlocksRoot != "" {
				blocks := tx.GetMap("blocks")
				blocks.Set(tx, "entry", "live")
				if r.BlocksRoot == "emptied" {
					blocks.Delete(tx, "entry")
				}
			}
		})
		_, err := execute(Request{Namespace: "content", Baseline: crdt.EncodeStateAsUpdateV1(d, nil)}, false)
		if (err == nil) != r.Valid {
			t.Errorf("%s: %v", r.Name, err)
		}
	}
}
