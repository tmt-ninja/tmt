package proof

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"path/filepath"
	"strings"
	"testing"
)

func blockID(n int) string { return fmt.Sprintf("10000000-0000-4000-8000-%012d", n) }

// world is one owner and several tabs on a network that delays, loses and cuts.
type world struct {
	count     map[rune]int // of the few letters everyone types in keepAll, less those in drafts
	typedKeep map[rune]int
	reloads   int
	drafts    int
	t         testing.TB
	r         *rand.Rand
	store     *Store
	page      *Page
	tabs      []*tabEnd
	blocks    []string
	typed     map[rune]bool // false once someone deleted it
	letter    rune
	nextID    int
	crashes   int
	cuts      int
	resent    int
	lost      int // answers lost after the change was stored
	away      int // came back too late for the kept changes
	changes   int
	keepAll   bool // nobody deletes, so every letter must be there
}

type tabEnd struct {
	Tab
	device string
	sub    *Sub
	up     *Change // sent, not yet at the owner
	sleep  int     // steps it stays away
}

func newWorld(t testing.TB, seed int64, tabs int) *world {
	r := rand.New(rand.NewSource(seed))
	store, err := openStore(t.Context(), filepath.Join(t.TempDir(), "p.db"), "OFF")
	must(t, err)
	t.Cleanup(func() { store.Close() })
	w := &world{t: t, r: r, store: store, typed: map[rune]bool{}, count: map[rune]int{}, typedKeep: map[rune]int{}, letter: 0x4e00, nextID: 100}
	blocks := object{}
	for n := range 4 {
		id := blockID(n)
		w.blocks = append(w.blocks, id)
		kind, props := "paragraph", object{}
		if n%2 == 1 {
			kind, props = "todo", object{"checked": false}
		}
		blocks[id] = object{"type": kind, "parent": "root", "pos": string(rune('a' + n)), "props": props, "text": text("Start.")}
	}
	// Two tabs on every device.
	var names []string
	for n := range (tabs + 1) / 2 {
		names = append(names, fmt.Sprintf("d%d", n))
	}
	must(t, store.Create(t.Context(), "p", plainJSON(blocks).(object), names...))
	w.page, err = Open(t.Context(), store, "p")
	must(t, err)
	for n := range tabs {
		w.tabs = append(w.tabs, &tabEnd{Tab: Tab{Writer: fmt.Sprintf("w%d", n)}, device: names[n/2]})
	}
	return w
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (w *world) join(e *tabEnd) {
	sub, joined, err := w.page.Join(context.Background(), e.device, e.Writer, !e.Met, e.Rev)
	must(w.t, err)
	e.sub = sub
	if joined.Page != nil && e.Rev > 0 {
		w.away++
	}
	must(w.t, e.Rejoin(joined, e.Writer+"'"))
	if !e.Met {
		w.join(e)
		return
	}
	if e.Sending() {
		w.resent++
	}
	e.up = nil
}

func (w *world) cut(e *tabEnd) {
	if e.sub != nil {
		w.page.Leave(e.sub)
		e.sub = nil
	}
	e.up = nil
}

func (w *world) edit(e *tabEnd) {
	id := w.blocks[w.r.Intn(len(w.blocks))]
	switch n := w.r.Intn(20); {
	case n < 11:
		at := w.r.Intn(len([]rune(e.Text(id))) + 1)
		letter := w.letter + 1
		if w.keepAll { // everyone types the same few letters, often at one place
			letter = rune('x' + w.r.Intn(3))
			at = min(at, w.r.Intn(3))
			w.count[letter]++
			w.typedKeep[letter]++
		} else {
			w.letter++
			w.typed[letter] = true
		}
		e.Type(Op{ID: id, Text: Delta{}.add(Step{Keep: at}).add(Step{Insert: string(letter)})})
	case n < 14:
		if w.keepAll {
			return
		}
		shown := []rune(e.Text(id))
		if len(shown) == 0 {
			return
		}
		at := w.r.Intn(len(shown))
		gone := min(1+w.r.Intn(4), len(shown)-at)
		for _, c := range shown[at : at+gone] {
			if w.typed[c] {
				w.typed[c] = false
			}
		}
		e.Type(Op{ID: id, Text: Delta{}.add(Step{Keep: at}).add(Step{Delete: gone})})
	case n < 16:
		if length := len([]rune(e.Text(id))); length > 1 {
			from := w.r.Intn(length - 1)
			e.Type(Op{ID: id, Format: &Format{From: from, To: from + 1 + w.r.Intn(length-from-1), Mark: "bold", Value: w.r.Intn(2) == 0}})
		}
	case n < 17:
		w.nextID++
		e.Type(Op{ID: blockID(w.nextID), Block: object{"op": "insert", "id": blockID(w.nextID), "type": "paragraph", "after": id, "text": "New."}})
	case n < 18:
		if after := w.blocks[w.r.Intn(len(w.blocks))]; after != id {
			e.Type(Op{ID: id, Block: object{"op": "move", "id": id, "after": after}})
		}
	default:
		e.Type(Op{ID: id, Block: object{"op": []string{"delete", "restore"}[w.r.Intn(2)], "id": id}})
	}
}

// step lets one thing happen.
func (w *world) step(trouble bool) {
	e := w.tabs[w.r.Intn(len(w.tabs))]
	switch n := w.r.Intn(100); {
	case n < 35:
		if e.Rev > 0 {
			w.edit(e)
		}
	case n < 55:
		if e.sub != nil && e.up == nil {
			if c, ok := e.Next(); ok {
				e.up = &c
			}
		}
	case n < 75:
		if e.up != nil && e.sub != nil {
			c := *e.up
			e.up = nil
			_, err := w.page.Change(context.Background(), e.sub, c, int64(w.changes))
			if errors.Is(err, ErrTooOld) {
				w.cut(e)
				return
			}
			must(w.t, err)
			w.changes++
			if trouble && w.r.Intn(20) == 0 {
				w.lost++
				w.cut(e) // stored, and the answer never arrives
			}
		}
	case n < 94:
		if e.sub == nil {
			if e.sleep--; e.sleep < 0 {
				w.join(e)
			}
			return
		}
		w.receive(e, 1+w.r.Intn(4))
	case n < 98:
		if trouble && e.sub != nil {
			w.cuts++
			w.cut(e)
			if w.r.Intn(2) == 0 {
				w.reloads++
				e.Tab = Load(e.Save())
			}
			if w.keepAll && w.r.Intn(4) == 0 {
				e.sleep = 60
			}
		}
	case trouble && w.r.Intn(4) == 0:
		w.crashes++
		for _, e := range w.tabs {
			e.sub, e.up = nil, nil
		}
		page, err := Open(context.Background(), w.store, "p")
		must(w.t, err)
		w.page = page
	}
}

func (w *world) receive(e *tabEnd, n int) {
	for range n {
		select {
		case a, ok := <-e.sub.Out:
			if !ok {
				e.sub = nil
				return
			}
			must(w.t, e.Take(a))
		default:
			return
		}
	}
}

func (w *world) settle() {
	for quiet := 0; quiet < 2; {
		busy := false
		for _, e := range w.tabs {
			if e.sub == nil {
				w.join(e)
			}
			w.receive(e, 1000)
			if e.sub == nil {
				busy = true
				continue
			}
			c, ok := e.Next()
			if !ok {
				continue
			}
			busy = true
			if _, err := w.page.Change(context.Background(), e.sub, c, 0); errors.Is(err, ErrTooOld) {
				w.cut(e)
				continue
			} else {
				must(w.t, err)
			}
			w.receive(e, 1000)
		}
		if quiet++; busy {
			quiet = 0
		}
	}
}

func (w *world) check(seed int64) {
	w.t.Helper()
	view, rev := w.page.View()
	stored, err := Open(context.Background(), w.store, "p")
	must(w.t, err)
	if again, at := stored.View(); at != rev || !same(again, view) {
		w.t.Fatalf("seed %d: what is stored differs from the owner's page", seed)
	}
	for _, e := range w.tabs {
		if e.Rev != rev || !same(e.Blocks, view) {
			w.t.Fatalf("seed %d: %s ends on another page", seed, e.Writer)
		}
	}
	var all strings.Builder
	for _, b := range view {
		all.WriteString(b.(object)["text"].(object)["s"].(string))
	}
	// What several typed and nobody deleted is on the page, or kept for the person.
	for _, e := range w.tabs {
		if !w.keepAll && len(e.Drafts) > 0 {
			w.t.Fatalf("seed %d: %s could not place typing", seed, e.Writer)
		}
		for _, d := range e.Drafts {
			w.drafts++
			for letter := range w.count {
				w.count[letter] -= strings.Count(d.Shown, string(letter)) - strings.Count(d.From, string(letter))
			}
		}
	}
	for letter, want := range w.count {
		if n := strings.Count(all.String(), string(letter)); n != want {
			w.t.Fatalf("seed %d: %q is on the page %d times, want %d", seed, letter, n, want)
		}
	}
	for letter, kept := range w.typed {
		want := 0
		if kept {
			want = 1
		}
		if n := strings.Count(all.String(), string(letter)); n != want {
			w.t.Fatalf("seed %d: %q is on the page %d times, want %d", seed, letter, n, want)
		}
	}
}

func TestRandomEditsMeet(t *testing.T) {
	var cuts, crashes, resent, lost, changes, letters int
	for seed := range int64(300) {
		w := newWorld(t, seed, 3+int(seed%8))
		for range 3000 {
			w.step(true)
		}
		w.settle()
		w.check(seed)
		cuts, crashes, resent, lost = cuts+w.cuts, crashes+w.crashes, resent+w.resent, lost+w.lost
		_, rev := w.page.View()
		changes, letters = changes+int(rev)-1, letters+len(w.typed)
		w.store.Close()
	}
	t.Logf("300 runs, 3 to 10 tabs: %d changes, %d letters typed, %d cuts, %d owner restarts, %d lost answers, %d sent again", changes, letters, cuts, crashes, lost, resent)
}

// Tabs that were away longer than the owner keeps changes for come back too.
func TestLongAbsenceKeepsTyping(t *testing.T) {
	defer func(n uint64) { Kept = n }(Kept)
	Kept = 15
	var away, letters, drafts, reloads int
	for seed := range int64(100) {
		w := newWorld(t, seed, 4)
		w.keepAll = true
		for range 3000 {
			w.step(true)
		}
		w.settle()
		w.check(seed)
		away, drafts, reloads = away+w.away, drafts+w.drafts, reloads+w.reloads
		for _, n := range w.typedKeep {
			letters += n
		}
		w.store.Close()
	}
	if away == 0 || drafts == 0 {
		t.Fatal("no tab was away for long, or every letter could be placed")
	}
	t.Logf("100 runs: %d letters x, y and z typed, %d reloads, %d returns after more than %d changes, %d drafts kept", letters, reloads, away, Kept, drafts)
}
