package colabdecoder

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/reearth/ygo/crdt"
	"github.com/reearth/ygo/encoding"
)

func TestCanonicalUpdatePreservesInputAndStringClocks(t *testing.T) {
	// Write with the library encoder, including multi-byte client and clock
	// values and an origin-linked item with a redundant parent-key bit.
	encode := func(info byte) []byte {
		e := encoding.NewEncoder()
		for _, n := range []uint64{1, 1, 16385, 128} {
			e.WriteVarUint(n)
		}
		e.WriteUint8(info)
		e.WriteVarUint(16385)
		e.WriteVarUint(127)
		e.WriteVarString("a🎈界")
		for _, n := range []uint64{1, 16385, 1, 128, 4} {
			e.WriteVarUint(n)
		}
		return e.Bytes()
	}
	raw := encode(v1String | v1Origin | v1ParentSub)
	before := slices.Clone(raw)
	got, err := canonicalUpdate(raw)
	if err != nil || !slices.Equal(raw, before) || !slices.Equal(got, encode(v1String|v1Origin)) {
		t.Fatal("canonical update changed input or encoded different bytes", err)
	}
	d := encoding.NewDecoder(got)
	for range 4 {
		if _, err := d.ReadVarUint(); err != nil {
			t.Fatal(err)
		}
	}
	if _, length, err := scanStruct(d); err != nil || length != 4 {
		t.Fatalf("string occupies %d UTF-16 units, want 4: %v", length, err)
	}
}

func deletions(t *testing.T, update []byte) *crdt.IDSet {
	t.Helper()
	d := crdt.New(crdt.WithGC(false))
	if err := crdt.ApplyUpdateV1(d, update, nil); err != nil {
		t.Fatal(err)
	}
	return crdt.DeleteSetFromDoc(d)
}

func idsOf(set *crdt.IDSet) int {
	n := 0
	for _, client := range set.Clients() {
		for _, r := range set.Ranges(client) {
			n += int(r.Len)
		}
	}
	return n
}

// Every edit of a long history carries its own deletions and no earlier one,
// so its size follows the change, not the page's past. Together the updates
// still hold every deletion, also for a reader that merges them.
func TestAnEditCarriesOnlyItsOwnDeletions(t *testing.T) {
	random := rand.New(rand.NewPCG(8101, 2))
	prose := func() string {
		var words []string
		for range 12 {
			words = append(words, fmt.Sprintf("%x", random.IntN(1<<20)))
		}
		return strings.Join(words, " ")
	}
	lines := make([]string, 20)
	for i := range lines {
		lines[i] = prose()
	}
	state := object{"html": strings.Join(lines, "\n"), "meta": object{"title": "Page", "originalAuthor": "creator", "publisherAgent": "creator"}}
	d := crdt.New(crdt.WithGC(false))
	declare(d, "content")
	empty, err := project(d, "content")
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := changeContent(d, nil, empty, state, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	first, last := 0, 0
	removed := 0
	for n := range 300 {
		lines[random.IntN(len(lines))] = prose()
		// Each edit is made from the stored updates, as a new child does it.
		doc, before, err := contentDoc(inputs)
		if err != nil {
			t.Fatal(err)
		}
		next := object{"html": strings.Join(lines, "\n"), "meta": state["meta"]}
		known := crdt.DeleteSetFromDoc(doc)
		updates, err := changeContent(doc, inputs, before, next, 64<<10)
		if err != nil || len(updates) != 1 {
			t.Fatalf("edit %d: %d updates, %v", n, len(updates), err)
		}
		now := crdt.DeleteSetFromDoc(doc)
		entry := carried(t, updates[0])
		if fresh := idsOf(crdt.ExcludeIDSet(now, known)); entry != fresh {
			t.Fatalf("edit %d carries %d deletions and made %d", n, entry, fresh)
		}
		removed += entry
		if n < 50 {
			first += len(updates[0])
		} else if n >= 250 {
			last += len(updates[0])
		}
		inputs = append(inputs, updates...)
	}
	if last > first*3/2 {
		t.Errorf("fifty edits took %d bytes at first and %d after 250 edits", first, last)
	}
	doc, view, err := contentDoc(inputs)
	if err != nil {
		t.Fatal(err)
	}
	merged, err := crdt.MergeUpdatesV1(inputs...)
	if err != nil {
		t.Fatal(err)
	}
	if got := idsOf(crdt.DeleteSetFromDoc(doc)); got != removed || idsOf(deletions(t, merged)) != removed {
		t.Errorf("%d deletions after a replay, %d after a merge, %d made", got, idsOf(deletions(t, merged)), removed)
	}
	if view["html"] != strings.Join(lines, "\n") {
		t.Error("a replay shows another page")
	}
}

// Two writers edit from the same state. Whatever order their updates arrive
// in, both readers end with the same page and the same deletions.
func TestConcurrentEditsKeepBothDeletions(t *testing.T) {
	base := object{"html": "one two three four five", "meta": object{"title": "Page", "originalAuthor": "creator", "publisherAgent": "creator"}}
	d := crdt.New(crdt.WithGC(false))
	declare(d, "content")
	empty, err := project(d, "content")
	if err != nil {
		t.Fatal(err)
	}
	inputs, err := changeContent(d, nil, empty, base, 64<<10)
	if err != nil {
		t.Fatal(err)
	}
	write := func(inputs [][]byte, html string) [][]byte {
		doc, before, err := contentDoc(inputs)
		if err != nil {
			t.Fatal(err)
		}
		updates, err := changeContent(doc, inputs, before, object{"html": html, "meta": base["meta"]}, 64<<10)
		if err != nil {
			t.Fatal(err)
		}
		return updates
	}
	a := write(inputs, "two three four five")
	a = append(a, write(slices.Concat(inputs, a), "three four five")...)
	b := write(inputs, "one two three four")
	var views []object
	var gone []int
	for _, order := range [][][]byte{slices.Concat(inputs, a, b), slices.Concat(inputs, b, a), slices.Concat(b, inputs, a)} {
		doc, view, err := contentDoc(order)
		if err != nil {
			t.Fatal(err)
		}
		views, gone = append(views, view), append(gone, idsOf(crdt.DeleteSetFromDoc(doc)))
	}
	if views[0]["html"] != "three four" || !reflect.DeepEqual(views[0], views[1]) || !reflect.DeepEqual(views[0], views[2]) || gone[0] != gone[1] || gone[0] != gone[2] {
		t.Errorf("%v, deletions %v", views, gone)
	}
}

// carried counts the deleted positions an update itself names.
func carried(t *testing.T, update []byte) (n int) {
	t.Helper()
	d := encoding.NewDecoder(update)
	number := func() int {
		v, err := d.ReadVarUint()
		if err != nil {
			t.Fatal(err)
		}
		return int(v)
	}
	for range number() {
		structs := number()
		number() // client
		number() // clock
		for range structs {
			if _, _, err := scanStruct(d); err != nil {
				t.Fatal(err)
			}
		}
	}
	for range number() {
		number() // client
		for range number() {
			number() // clock
			n += number()
		}
	}
	return n
}
