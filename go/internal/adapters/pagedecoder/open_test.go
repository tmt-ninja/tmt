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
	"time"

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

// contentOwner gives its children a minute: these tests are about content, and
// a loaded runner takes longer than a page may (#9075).
func contentOwner(t *testing.T, f childFixture) *Owner {
	t.Helper()
	owner, err := NewOwner(f.program)
	if err != nil {
		t.Fatal(err)
	}
	if err := owner.SetDeadline(time.Minute); err != nil {
		t.Fatal(err)
	}
	return owner
}

// openPageFixture is a page of blocks this owner wrote, and how many children ran.
func openPageFixture(t *testing.T) (*Owner, childFixture, Batch, object) {
	t.Helper()
	f := newChildFixture(t, "")
	owner := contentOwner(t, f)
	page := object{"html": "", "meta": object{"title": "Page", "pageType": "blocks"}, "blocks": object{}}
	updates, err := owner.InitialUpdates(page, nil)
	if err != nil {
		t.Fatal(err)
	}
	return owner, f, Batch{Namespace: "content", Updates: updates, OwnPage: blockName(0)}, page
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
			read, err := contentOwner(t, f).Decode(batch, nil)
			if err != nil || !reflect.DeepEqual(read.Projection, view) {
				t.Fatalf("after edit %d a child reads another page: %v", i, err)
			}
		}
	}
}

// An edit that was prepared and not stored leaves no trace in the next one.
func TestAnEditThatWasNotStoredIsForgotten(t *testing.T) {
	owner, f, batch, view := openPageFixture(t)
	first, shown, err := owner.PrepareContent(batch, view, insertBlock(t, 1), nil)
	if err != nil {
		t.Fatal(err)
	}
	batch, view = batch.with(first), shown
	if _, _, err = owner.PrepareContent(batch, view, insertBlock(t, 2), nil); err != nil {
		t.Fatal(err)
	}
	stored, shown, err := owner.PrepareContent(batch, view, insertBlock(t, 3), nil)
	if err != nil {
		t.Fatal(err)
	}
	read, err := contentOwner(t, f).Decode(batch.with(stored), nil)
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
	batch.OwnPage = ""
	f.forget(t)
	if _, _, err := owner.PrepareContent(batch, view, insertBlock(t, 1), nil); err != nil {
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
		p.keep(&openPage{page: blockName(n), input: key, size: size, used: time.Now(), edits: crdt.New()})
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

// Combining a page's updates makes other bytes of it. Only the last ones stay
// open, and an edit on those that were dropped is still what a child makes.
func TestOnlyTheLastInputOfAPageStaysOpen(t *testing.T) {
	owner, f, batch, view := openPageFixture(t)
	other := batch
	other.OwnPage = blockName(1)
	if _, _, err := owner.PrepareContent(other, view, insertBlock(t, 1), nil); err != nil {
		t.Fatal(err)
	}
	var dropped Batch
	var shown object
	for i := 1; i <= 4; i++ {
		updates, next, err := owner.PrepareContent(batch, view, insertBlock(t, i), nil)
		if err != nil {
			t.Fatal(err)
		}
		dropped, shown = batch.with(updates), next
		combined, err := owner.RebuildContent(dropped.inputs(), nil)
		if err != nil {
			t.Fatal(err)
		}
		batch, view = Batch{Namespace: "content", Baseline: combined.Merged, OwnPage: batch.OwnPage}, next
	}
	if len(owner.open.held) != 2 || owner.open.held[0].page != other.OwnPage {
		t.Fatal("open documents of two pages:", len(owner.open.held))
	}
	if _, _, err := owner.PrepareContent(batch, view, insertBlock(t, 5), nil); err != nil {
		t.Fatal(err)
	}
	f.forget(t)
	updates, next, err := owner.PrepareContent(dropped, shown, insertBlock(t, 6), nil)
	if err != nil || f.recordedPID(t) != 0 {
		t.Fatal("the dropped input was not opened again here", err)
	}
	read, err := contentOwner(t, f).Decode(dropped.with(updates), nil)
	if err != nil || !reflect.DeepEqual(read.Projection, next) {
		t.Fatal("a child reads another page", err)
	}
}

// Nothing can stop a decode in this process, so a page that took too long once
// is left to a child, and so is an edit that panics.
func TestAPageThatIsSlowHereIsLeftToAChild(t *testing.T) {
	owner, f, batch, view := openPageFixture(t)
	_, next, err := owner.PrepareContent(batch, view, insertBlock(t, 1), nil)
	if err != nil {
		t.Fatal(err)
	}
	if owner.open.edit(batch, view, next, 0, nil) == nil {
		t.Fatal("the edit itself was fine")
	}
	f.forget(t)
	if _, _, err := owner.PrepareContent(batch, view, insertBlock(t, 1), nil); err != nil || f.recordedPID(t) == 0 {
		t.Fatal("the slow page was edited here again", err)
	}
	other := batch
	other.OwnPage = blockName(1)
	f.forget(t)
	if _, _, err := owner.PrepareContent(other, view, insertBlock(t, 1), nil); err != nil || f.recordedPID(t) != 0 {
		t.Fatal("another page needs a child too", err)
	}

	owner.open.keep(&openPage{input: batch.digest(), view: view, used: time.Now()}) // without documents
	f.forget(t)
	if _, _, err := owner.PrepareContent(other, view, insertBlock(t, 2), nil); err != nil || f.recordedPID(t) == 0 {
		t.Fatal("a panic was not handed to a child", err)
	}
}

func TestIdlePagesAreClosed(t *testing.T) {
	owner, _, batch, view := openPageFixture(t)
	start := time.Now()
	if _, _, err := owner.PrepareContent(batch, view, insertBlock(t, 1), nil); err != nil {
		t.Fatal(err)
	}
	if owner.CloseIdle(start); len(owner.open.held) != 1 {
		t.Fatal("a page in use was closed")
	}
	if owner.CloseIdle(time.Now()); len(owner.open.held) != 0 {
		t.Fatal("an idle page stays open")
	}
}

func insertBlock(t *testing.T, n int) ContentEdit {
	t.Helper()
	return blockOps(t, object{"op": "insert", "id": blockName(n), "type": "paragraph", "text": fmt.Sprint(n)})
}
