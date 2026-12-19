package colabdecoder

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/reearth/ygo/crdt"
)

func blockOps(t *testing.T, ops ...object) ContentEdit {
	t.Helper()
	raw, err := json.Marshal(object{"ops": ops})
	if err != nil {
		t.Fatal(err)
	}
	body := object{}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := d.Decode(&body); err != nil {
		t.Fatal(err)
	}
	return ContentEdit{Structured: object{"kind": "blocks", "action": "block.batch", "body": body,
		"attribution": object{"writerId": blockName(0), "timeMs": json.Number("1700000000000")}}}
}

func blockName(n int) string { return fmt.Sprintf("10000000-0000-4000-8000-%012d", n) }

// openPageFixture is a page of blocks this owner wrote, and how many children ran.
func openPageFixture(t *testing.T) (*Owner, childFixture, Batch, object) {
	t.Helper()
	f := newChildFixture(t, "")
	owner, err := NewOwner(f.program)
	if err != nil {
		t.Fatal(err)
	}
	page := object{"html": "", "meta": object{"title": "Page", "pageType": "blocks"}, "blocks": object{}}
	updates, err := owner.InitialUpdates(page, nil)
	if err != nil {
		t.Fatal(err)
	}
	return owner, f, Batch{Namespace: "content", Updates: updates, Mine: true}, page
}

// Every edit on an open page is what a child makes of the stored bytes.
func TestEditsOfAnOpenPageAreWhatAChildReads(t *testing.T) {
	owner, f, batch, view := openPageFixture(t)
	r := rand.New(rand.NewSource(8101))
	var live []string
	for i := 1; i <= 120; i++ {
		var op object
		pick := func() string { return live[r.Intn(len(live))] }
		switch n := r.Intn(10); {
		case len(live) < 3 || n < 3:
			op = object{"op": "insert", "id": blockName(i), "type": "paragraph", "text": fmt.Sprintf("Block %d 😀", i)}
			live = append(live, blockName(i))
		case n == 3:
			id := pick()
			op = object{"op": "delete", "id": id}
			live = slices.DeleteFunc(live, func(s string) bool { return s == id })
		case n == 4:
			id := pick()
			text, _ := asObject(asObject(asObject(view["blocks"])[id])["text"])["s"].(string)
			op = object{"op": "text", "id": id, "format": object{"from": 0, "to": min(4, len([]rune(text))), "mark": "bold", "value": true}}
			if text == "" {
				op = object{"op": "text", "id": id, "base": "", "set": "again"}
			}
		default:
			id := pick()
			text, _ := asObject(asObject(asObject(view["blocks"])[id])["text"])["s"].(string)
			at := r.Intn(len([]rune(text)) + 1)
			next := string([]rune(text)[:at]) + strings.Repeat("é😀", r.Intn(3)) + fmt.Sprint(i)
			op = object{"op": "text", "id": id, "base": text, "set": next}
		}
		f.forget(t)
		updates, next, err := owner.PrepareContent(batch, view, blockOps(t, op), nil)
		if err != nil {
			t.Fatalf("edit %d %v: %v", i, op, err)
		}
		if f.recordedPID(t) != 0 {
			t.Fatalf("edit %d started a child", i)
		}
		batch, view = batch.with(updates), next
		if i%10 == 0 {
			reader, err := NewOwner(f.program)
			if err != nil {
				t.Fatal(err)
			}
			read, err := reader.Decode(batch, nil)
			if err != nil || !reflect.DeepEqual(read.Projection, view) {
				t.Fatalf("after edit %d a child reads another page: %v", i, err)
			}
		}
	}
}

// An edit that was prepared and not stored leaves no trace in the next one.
func TestAnEditThatWasNotStoredIsForgotten(t *testing.T) {
	owner, f, batch, view := openPageFixture(t)
	insert := func(n int) ContentEdit {
		return blockOps(t, object{"op": "insert", "id": blockName(n), "type": "paragraph", "text": fmt.Sprint(n)})
	}
	first, shown, err := owner.PrepareContent(batch, view, insert(1), nil)
	if err != nil {
		t.Fatal(err)
	}
	batch, view = batch.with(first), shown
	if _, _, err = owner.PrepareContent(batch, view, insert(2), nil); err != nil {
		t.Fatal(err)
	}
	stored, shown, err := owner.PrepareContent(batch, view, insert(3), nil)
	if err != nil {
		t.Fatal(err)
	}
	reader, err := NewOwner(f.program)
	if err != nil {
		t.Fatal(err)
	}
	read, err := reader.Decode(batch.with(stored), nil)
	if err != nil || !reflect.DeepEqual(read.Projection, shown) {
		t.Fatalf("the next edit needs the one not stored: %v", err)
	}
	blocks := asObject(asObject(read.Projection)["blocks"])
	if len(blocks) != 2 || blocks[blockName(2)] != nil {
		t.Fatalf("blocks %v", blocks)
	}
}

// Content another writer signed is decoded in a child, as any stranger's is.
func TestAnotherWritersContentNeedsAChild(t *testing.T) {
	owner, f, batch, view := openPageFixture(t)
	batch.Mine = false
	f.forget(t)
	if _, _, err := owner.PrepareContent(batch, view, blockOps(t, object{"op": "insert", "id": blockName(1), "type": "paragraph", "text": "x"}), nil); err != nil {
		t.Fatal(err)
	}
	if f.recordedPID(t) == 0 || len(owner.open.held) != 0 {
		t.Fatal("the content was decoded here")
	}
}

func TestOpenPagesStayWithinTheirBounds(t *testing.T) {
	var p openPages
	add := func(n, size int) [32]byte {
		key := [32]byte{byte(n)}
		p.keep(&openPage{input: key, size: size, edits: crdt.New()})
		return key
	}
	first := add(1, 1)
	for n := 2; n <= openPagesKept+1; n++ {
		add(n, 1)
	}
	if len(p.held) != openPagesKept || p.take(first) != nil {
		t.Fatal("kept too many pages", len(p.held))
	}
	last := add(50, openBytesKept)
	if len(p.held) != 1 {
		t.Fatal("kept too many bytes", len(p.held))
	}
	if p.take(last) == nil || p.take(last) != nil {
		t.Fatal("two edits got one page")
	}
}
