package pageowner

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

const (
	pageID = "10000000-0000-4000-8000-000000009999"
	start  = uint64(1_900_000_000_000)
	day    = uint64(24 * 60 * 60 * 1000)
)

func TestMain(m *testing.M) {
	if len(os.Args) == 4 && os.Args[1] == "__typists" {
		typists(os.Args[2], os.Args[3])
	}
	os.Exit(clitest.RunGuarded(m, false))
}

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func blockID(n int) string { return fmt.Sprintf("10000000-0000-4000-8000-%012d", n) }
func num(n uint64) string  { return strconv.FormatUint(n, 10) }

func paragraph(pos, text string) object {
	return object{"type": "paragraph", "parent": "root", "pos": pos, "props": object{}, "text": object{"s": text, "marks": []any{}}}
}

func fourBlocks() object {
	blocks := object{}
	for n := range 4 {
		blocks[blockID(n)] = paragraph(string(rune('a'+n)), "Start.")
	}
	return blocks
}

func openStore(t testing.TB, root string) *pagestore.Store {
	t.Helper()
	key, err := pagestore.FindKeyFile(root, "space", func(string) string { return "" }, "/nonexistent")
	must(t, err)
	store, err := pagestore.Open(context.Background(), root, "space", key)
	must(t, err)
	t.Cleanup(func() { store.Close() })
	return store
}

// newPage stores a page that these devices may change. It does not wait for
// the disk.
func newPage(t testing.TB, blocks object, devices ...string) (*pagestore.Store, *Page) {
	t.Helper()
	pagestore.FastForTests = true
	defer func() { pagestore.FastForTests = false }()
	store := openStore(t, filepath.Join(t.TempDir(), "data"))
	return store, fill(t, store, blocks, devices...)
}

func fill(t testing.TB, store *pagestore.Store, blocks object, devices ...string) *Page {
	t.Helper()
	content, err := PageState(object{"meta": object{"title": "Page", "pageType": "blocks"}, "blocks": blocks})
	must(t, err)
	must(t, create(t.Context(), store, pageID, content, start))
	p, err := open(t.Context(), store, alone{}, &gate{}, pageID)
	must(t, err)
	for _, d := range devices {
		must(t, p.Admit(t.Context(), d))
	}
	return p
}

// alone is a space.db that nobody else writes.
type alone struct{}

func (alone) MarkUnwritten(context.Context, string, string) error { return nil }
func (alone) CatchUp(context.Context, string) error               { return nil }

func reopen(t testing.TB, store *pagestore.Store) *Page {
	t.Helper()
	p, err := open(context.Background(), store, alone{}, &gate{}, pageID)
	must(t, err)
	return p
}

// world is one owner and several tabs on a network that delays, loses and cuts.
type world struct {
	t        testing.TB
	seed     int64
	r        *rand.Rand
	store    *pagestore.Store
	page     *Page
	at       uint64
	tabs     []*tabEnd
	kept     map[rune]bool // each letter typed once; false once someone deleted it
	count    map[rune]int  // of the few letters everyone types in sameLetters
	letter   rune
	nextID   int
	away     bool // some tabs stay away for long, nobody deletes, and all type the same letters
	restarts int
	cuts     int
	resent   int
	lost     int
	long     int
	drafts   int
	hidden   int // changes that reached a deleted block
	back     int
}

type tabEnd struct {
	tab
	device string
	sub    *Sub
	up     *colabschema.PageChange // sent, not yet at the owner
	sleep  int                     // steps it stays away
}

func newWorld(t testing.TB, seed int64, tabs int) *world {
	w := &world{t: t, seed: seed, r: rand.New(rand.NewSource(seed)), at: start, kept: map[rune]bool{}, count: map[rune]int{}, letter: 0x4e00, nextID: 100}
	var devices []string
	for n := range (tabs + 1) / 2 { // two tabs on every device
		devices = append(devices, fmt.Sprint("d", n))
	}
	w.store, w.page = newPage(t, fourBlocks(), devices...)
	for n := range tabs {
		w.tabs = append(w.tabs, &tabEnd{tab: tab{Writer: fmt.Sprint("w", n)}, device: devices[n/2]})
	}
	return w
}

func (w *world) join(e *tabEnd) {
	sub, joined, err := w.page.Join(context.Background(), e.device, "", e.Writer, !e.Met, e.Revision, w.at)
	must(w.t, err)
	e.sub = sub
	if joined.Page != nil && e.Revision > 0 {
		w.long++
	}
	must(w.t, e.rejoin(joined, e.Writer+"'"))
	if !e.Met {
		w.join(e)
		return
	}
	if e.Flight != nil {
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
	ids := slices.Sorted(maps.Keys(e.Blocks))
	if len(ids) == 0 {
		return
	}
	id := ids[w.r.Intn(len(ids))]
	if slices.ContainsFunc(e.own(), func(o op) bool { return o.Edit != nil }) {
		return // this tab does not show such an edit before the owner made it
	}
	switch n := w.r.Intn(20); {
	case w.away: // everyone types the same few letters, often at one place
		at, letter := w.r.Intn(min(3, len([]rune(e.text(id)))+1)), rune('x'+w.r.Intn(3))
		w.count[letter]++
		e.add(typed(id, steps(step{Keep: at}, step{Insert: string(letter)})...))
	case n < 10:
		at := w.r.Intn(len([]rune(e.text(id))) + 1)
		w.letter++
		w.kept[w.letter] = true
		e.add(typed(id, steps(step{Keep: at}, step{Insert: string(w.letter)})...))
	case n < 12:
		letters := []rune(e.text(id))
		if len(letters) == 0 {
			return
		}
		at := w.r.Intn(len(letters))
		gone := min(1+w.r.Intn(4), len(letters)-at)
		for _, c := range letters[at : at+gone] {
			if w.kept[c] {
				w.kept[c] = false
			}
		}
		e.add(typed(id, steps(step{Keep: at}, step{Delete: gone})...))
	case n < 14:
		if length := len([]rune(e.text(id))); length > 1 {
			from := w.r.Intn(length - 1)
			e.add(op{ID: id, Format: &colabschema.TextFormat{From: from, To: from + 1 + w.r.Intn(length-from-1), Mark: "bold", Value: w.r.Intn(2) == 0}})
		}
	case n < 15:
		w.nextID++
		e.add(edit(object{"op": "insert", "id": blockID(w.nextID), "type": "paragraph", "text": "New."}))
	case n < 16: // an agent's kind of edit
		if len(e.own()) > 0 {
			return
		}
		text := e.Blocks[id].(object)["text"].(object)["s"].(string)
		w.letter++
		w.kept[w.letter] = true
		e.add(edit(object{"op": "text", "id": id, "base": text, "set": text + string(w.letter), "overlap": "both"}))
	case n < 18:
		e.add(edit(object{"op": "delete", "id": id}))
	default:
		// Someone who remembers a block brings it back.
		e.add(edit(object{"op": "restore", "id": blockID(w.r.Intn(4))}))
	}
}

func steps(all ...step) (d []step) {
	return slices.DeleteFunc(all, func(s step) bool { return s == (step{}) })
}

func (w *world) change(e *tabEnd, c colabschema.PageChange) bool {
	w.at += uint64(w.r.Intn(60_000))
	out, err := w.page.Change(context.Background(), e.sub, c, attribution(w.at))
	if errors.Is(err, ErrTooOld) {
		w.cut(e)
		return false
	}
	if err != nil {
		w.t.Fatalf("seed %d: %s sends %+v on revision %d: %v", w.seed, e.Writer, c, w.page.now.revision, err)
	}
	for _, o := range out.Ops {
		if o.Hidden {
			w.hidden++
		}
	}
	return true
}

// step lets one thing happen.
func (w *world) step() {
	e := w.tabs[w.r.Intn(len(w.tabs))]
	switch n := w.r.Intn(100); {
	case n < 35:
		if e.Revision > 0 {
			w.edit(e)
		}
	case n < 55:
		if e.sub != nil && e.up == nil {
			if c, ok := e.next(); ok {
				e.up = &c
			}
		}
	case n < 75:
		if e.up != nil && e.sub != nil {
			c := *e.up
			e.up = nil
			if w.change(e, c) && w.r.Intn(20) == 0 {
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
		if e.sub != nil {
			w.cuts++
			w.cut(e)
			if w.r.Intn(2) == 0 {
				e.tab = reload(e.tab)
			}
			if w.away && w.r.Intn(4) == 0 {
				e.sleep = 60
			}
		}
	case w.r.Intn(4) == 0:
		w.restarts++
		for _, e := range w.tabs {
			e.sub, e.up = nil, nil
		}
		w.page = reopen(w.t, w.store)
	}
}

func (w *world) receive(e *tabEnd, n int) {
	for range n {
		select {
		case c, ok := <-e.sub.Out:
			if !ok {
				e.sub = nil
				return
			}
			must(w.t, e.take(c))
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
			c, ok := e.next()
			if !ok {
				continue
			}
			busy = true
			if w.change(e, c) {
				w.receive(e, 1000)
			}
		}
		if quiet++; busy {
			quiet = 0
		}
	}
}

// everything is a page's text, also of its deleted blocks.
func everything(t testing.TB, p *Page, at uint64) (visible, deleted string) {
	t.Helper()
	view, _ := p.View()
	rows, err := p.store.Trash(context.Background(), p.page, at)
	must(t, err)
	off, err := trashed(rows)
	must(t, err)
	read := func(blocks object) string {
		var all strings.Builder
		for _, b := range blocks {
			all.WriteString(b.(object)["text"].(object)["s"].(string))
		}
		return all.String()
	}
	for id := range off {
		if view.Blocks[id] != nil {
			t.Fatal("a block is on the page and in the trash")
		}
	}
	return read(view.Blocks), read(off)
}

func (w *world) check(seed int64) {
	w.t.Helper()
	view, revision := w.page.View()
	stored := reopen(w.t, w.store)
	if again, at := stored.View(); at != revision || !reflect.DeepEqual(again, view) {
		w.t.Fatalf("seed %d: what is stored differs from the owner's page", seed)
	}
	for _, e := range w.tabs {
		if e.Revision != revision || !reflect.DeepEqual(e.Blocks, view.Blocks) {
			w.t.Fatalf("seed %d: %s ends on another page", seed, e.Writer)
		}
	}
	visible, deleted := everything(w.t, stored, w.at)
	all := visible + deleted
	for _, e := range w.tabs {
		if !w.away && len(e.Drafts) > 0 {
			w.t.Fatalf("seed %d: %s could not place typing", seed, e.Writer)
		}
		for _, d := range e.Drafts { // kept for the person
			w.drafts++
			for letter := range w.count {
				w.count[letter] -= strings.Count(d.Shown, string(letter)) - strings.Count(d.From, string(letter))
			}
		}
	}
	want := maps.Clone(w.count)
	for letter, kept := range w.kept {
		want[letter] = 0
		if kept {
			want[letter] = 1
		}
	}
	for letter, want := range want {
		if n := strings.Count(all, string(letter)); n != want {
			w.t.Fatalf("seed %d: %q is stored %d times, want %d", seed, letter, n, want)
		}
	}
}

// runs is how many random worlds a test makes.
func runs(n int) int64 {
	if many, err := strconv.Atoi(os.Getenv("TMT_COLAB_RANDOM_RUNS")); err == nil {
		n = many
	}
	return int64(n)
}

// Typing, formatting, agents' edits, deleting and restoring from several tabs,
// two on each device, over lost answers, cuts, reloads and restarts. Everyone
// ends on the stored page, and every letter is there once.
func TestRandomEditsMeet(t *testing.T) {
	var sum world
	var letters, changes int
	for seed := range runs(40) {
		w := newWorld(t, seed, 3+int(seed%8))
		for range 2000 {
			w.step()
		}
		w.settle()
		w.check(seed)
		_, revision := w.page.View()
		letters, changes = letters+len(w.kept), changes+int(revision)
		sum.cuts, sum.restarts, sum.resent, sum.lost, sum.hidden = sum.cuts+w.cuts, sum.restarts+w.restarts, sum.resent+w.resent, sum.lost+w.lost, sum.hidden+w.hidden
		w.store.Close()
	}
	t.Logf("%d changes, %d letters typed, %d cuts, %d restarts, %d lost answers, %d sent again, %d in deleted blocks", changes, letters, sum.cuts, sum.restarts, sum.lost, sum.resent, sum.hidden)
	if sum.hidden == 0 || sum.lost == 0 || sum.resent == 0 || sum.restarts == 0 {
		t.Fatal("something never happened")
	}
}

// Tabs that were away longer than the owner keeps changes for come back too.
func TestLongAbsenceKeepsTyping(t *testing.T) {
	fewChanges(t, 15)
	var sum world
	letters := 0
	for seed := range runs(25) {
		w := newWorld(t, seed, 4)
		w.away, w.at = true, start
		for range 2000 {
			w.step()
		}
		for _, n := range w.count {
			letters += n
		}
		w.settle()
		w.check(seed)
		sum.long, sum.drafts = sum.long+w.long, sum.drafts+w.drafts
		w.store.Close()
	}
	t.Logf("%d letters x, y and z typed, %d long absences, %d drafts kept", letters, sum.long, sum.drafts)
	if sum.long == 0 || sum.drafts == 0 {
		t.Fatal("no tab was away for long, or every letter could be placed")
	}
}

// fewChanges keeps only so many changes, however recent they are.
func fewChanges(t *testing.T, n int) {
	was, bytes := keepChanges, keepBytes
	keepChanges, keepBytes = n, 0
	t.Cleanup(func() { keepChanges, keepBytes = was, bytes })
}

func joinTab(t *testing.T, p *Page, device string, b *tab) *Sub {
	t.Helper()
	sub, joined, err := p.Join(t.Context(), device, "", b.Writer, !b.Met, b.Revision, start)
	must(t, err)
	must(t, b.rejoin(joined, b.Writer+"'"))
	if !b.Met {
		return joinTab(t, p, device, b)
	}
	return sub
}

func typeAt(b *tab, at int, letters string) {
	b.add(typed(blockID(0), steps(step{Keep: at}, step{Insert: letters})...))
}

func send(t *testing.T, p *Page, sub *Sub, b *tab) colabschema.AppliedChange {
	t.Helper()
	c, ok := b.next()
	if !ok {
		t.Fatal("nothing to send")
	}
	out, err := p.Change(t.Context(), sub, c, attribution(start))
	must(t, err)
	return out
}

func news(t *testing.T, sub *Sub, b *tab) {
	t.Helper()
	for len(sub.Out) > 0 {
		must(t, b.take(<-sub.Out))
	}
}

func pageText(p *Page) string { view, _ := p.View(); return shown(view.Blocks, blockID(0), nil) }

func TestTwoTabsOfOneDeviceBothKeepTheirFirstChange(t *testing.T) {
	_, page := newPage(t, fourBlocks(), "laptop")
	a, b := tab{Writer: "a"}, tab{Writer: "b"}
	subA, subB := joinTab(t, page, "laptop", &a), joinTab(t, page, "laptop", &b)
	typeAt(&a, 0, "A")
	typeAt(&b, 6, "B")
	send(t, page, subA, &a)
	send(t, page, subB, &b)
	if got := pageText(page); got != "AStart.B" {
		t.Fatal(got)
	}
	// The same number with other content is refused, not taken for a repeat.
	other := colabschema.PageChange{Number: 1, Base: 1, Ops: []op{typed(blockID(0), step{Insert: "Z"})}}
	if _, err := page.Change(t.Context(), subA, other, attribution(start)); !errors.Is(err, ErrOther) {
		t.Fatal(err)
	}
	if _, _, err := page.Join(t.Context(), "phone", "", "a", false, 1, start); !errors.Is(err, ErrDenied) {
		t.Fatal("a writer moved to another device", err)
	}
}

// Both write the same letter at the same place, one of them away for long.
func TestTheSameLetterFromTwoPeopleIsNeverTakenForOne(t *testing.T) {
	for _, restart := range []bool{false, true} {
		for _, evict := range []bool{false, true} {
			fewChanges(t, map[bool]int{true: 2, false: 200}[evict])
			store, page := newPage(t, fourBlocks(), "a", "b", "c")
			a, b, c := tab{Writer: "a"}, tab{Writer: "b"}, tab{Writer: "c"}
			joinTab(t, page, "a", &a)
			subB, subC := joinTab(t, page, "b", &b), joinTab(t, page, "c", &c)
			typeAt(&a, 0, "x")
			typeAt(&b, 0, "x")
			a.next() // on its way when the connection breaks
			send(t, page, subB, &b)
			for range 5 {
				news(t, subC, &c)
				c.add(typed(blockID(1), step{Insert: "c"}))
				send(t, page, subC, &c)
			}
			if restart {
				page = reopen(t, store)
			}
			a = reload(a)
			subA := joinTab(t, page, "a", &a)
			a = reload(a) // the draft outlives another reload
			if !evict {
				send(t, page, subA, &a)
			}
			onPage, kept := strings.Count(pageText(page), "x"), 0
			for _, d := range a.Drafts {
				kept += strings.Count(d.Shown, "x") - strings.Count(d.From, "x")
			}
			if onPage+kept != 2 || evict != (kept == 1) {
				t.Fatalf("restart %v, evict %v: %d on the page, %d kept", restart, evict, onPage, kept)
			}
		}
	}
}

// Stored, the answer lost, someone else writes, two reloads, and more typing.
func TestARetryAfterReloadsAppliesOnce(t *testing.T) {
	_, page := newPage(t, fourBlocks(), "a", "b")
	a, b := tab{Writer: "a"}, tab{Writer: "b"}
	subA, subB := joinTab(t, page, "a", &a), joinTab(t, page, "b", &b)
	typeAt(&a, 0, "one ")
	first, _ := a.next()
	typeAt(&a, 4, "two ") // typed while the first is on its way
	out := send(t, page, subA, &a)
	if again, err := page.Change(t.Context(), subA, first, attribution(start)); err != nil || again.Revision != out.Revision {
		t.Fatal("a repeat on the same connection", again, err)
	}
	news(t, subB, &b)
	typeAt(&b, len("one Start."), " end")
	send(t, page, subB, &b)
	for range 2 {
		a = reload(a)
	}
	subA = joinTab(t, page, "a", &a)
	if a.Flight != nil || a.Number != 1 {
		t.Fatal("the stored change is not recognized")
	}
	send(t, page, subA, &a)
	if got := pageText(page); got != "one two Start. end" || len(a.Drafts) > 0 {
		t.Fatal(got, a.Drafts)
	}
}

// The owner has forgotten the writer: nobody knows what was stored, so the tab
// keeps its typing for the person and goes on under a new name.
func TestAForgottenWriterKeepsItsTyping(t *testing.T) {
	store, page := newPage(t, fourBlocks(), "a")
	a := tab{Writer: "a"}
	sub := joinTab(t, page, "a", &a)
	typeAt(&a, 0, "late ")
	send(t, page, sub, &a)
	set := NewSet(store, alone{}, nil, func(err error) { t.Error(err) })
	set.pages[pageID] = page
	set.used[pageID] = time.UnixMilli(int64(start + 31*day))
	set.Tend(t.Context(), time.UnixMilli(int64(start+31*day)), func() ([]string, error) { return []string{pageID}, nil })
	for range sub.Out { // the owner closed it, after its last news
	}
	page = reopen(t, store)
	sub = joinTab(t, page, "a", &a)
	if len(a.Drafts) != 1 || a.Drafts[0].Shown != "late Start." || a.Flight != nil || a.Writer == "a" {
		t.Fatalf("%+v", a)
	}
	typeAt(&a, 0, "new ")
	send(t, page, sub, &a)
	if got := pageText(page); got != "new late Start." {
		t.Fatal(got)
	}
}

// What was sent before the tab came back must not arrive after it did.
func TestAChangeFromTheFormerConnectionIsRefused(t *testing.T) {
	_, page := newPage(t, fourBlocks(), "a", "b")
	a, b := tab{Writer: "a"}, tab{Writer: "b"}
	former, subB := joinTab(t, page, "a", &a), joinTab(t, page, "b", &b)
	typeAt(&a, 0, "once ")
	late, _ := a.next() // still somewhere on the network
	typeAt(&b, 6, " b")
	send(t, page, subB, &b)
	sub := joinTab(t, page, "a", &a)
	if _, err := page.Change(t.Context(), former, late, attribution(start)); !errors.Is(err, ErrClosed) {
		t.Fatal("a change from before", err)
	}
	send(t, page, sub, &a)
	if got := pageText(page); got != "once Start. b" {
		t.Fatal(got)
	}
}

func TestARemovedDeviceIsCutOff(t *testing.T) {
	store, page := newPage(t, fourBlocks(), "a", "b")
	a, b := tab{Writer: "a"}, tab{Writer: "b"}
	joinTab(t, page, "a", &a)
	sub := joinTab(t, page, "b", &b)
	typeAt(&b, 0, "late")
	c, _ := b.next()
	must(t, page.Remove(t.Context(), "b"))
	if _, open := <-sub.Out; open {
		t.Fatal("a removed device is still connected")
	}
	for range 2 {
		if _, err := page.Change(t.Context(), sub, c, attribution(start)); !errors.Is(err, ErrClosed) {
			t.Fatal("a removed device wrote", err)
		}
		if _, _, err := page.Join(t.Context(), "b", "", "b", false, 1, start); !errors.Is(err, ErrDenied) {
			t.Fatal("a removed device came back", err)
		}
		page = reopen(t, store)
	}
}

// Changes that wait for the disk together are stored together, in their order,
// and each gets its own answer.
func TestWaitingChangesShareOneSave(t *testing.T) {
	store, page := newPage(t, fourBlocks(), "a")
	const people = 24
	results := make(chan error, people)
	var subs []*Sub
	for n := range people {
		sub, _, err := page.Join(t.Context(), "a", "", fmt.Sprint("w", n), true, 0, start)
		must(t, err)
		subs = append(subs, sub)
	}
	page.mu.Lock() // until all of them wait
	for n, sub := range subs {
		go func() {
			ops := []op{typed(blockID(n%4), step{Insert: string(rune(0x4e00 + n))})}
			switch n % 8 {
			case 5:
				ops = []op{edit(object{"op": "delete", "id": blockID(3)})}
			case 6:
				ops = []op{typed(blockID(0), step{Keep: 9999}, step{Delete: 1})} // refused
			case 7:
				ops = []op{edit(object{"op": "restore", "id": blockID(3)})}
			}
			_, err := page.Change(t.Context(), sub, colabschema.PageChange{Number: 1, Base: 1, Ops: ops}, attribution(start))
			if n%8 == 6 && errors.Is(err, colabschema.ErrDelta) {
				err = nil
			}
			results <- err
		}()
	}
	time.Sleep(50 * time.Millisecond)
	page.mu.Unlock()
	for range people {
		must(t, <-results)
	}
	view, revision := page.View()
	visible, deleted := everything(t, page, start)
	for n := range people {
		if n%8 < 5 && strings.Count(visible+deleted, string(rune(0x4e00+n))) != 1 {
			t.Errorf("the letter of %d is not there once", n)
		}
	}
	if want := uint64(1 + people - people/8); revision != want {
		t.Errorf("revision %d, want %d", revision, want)
	}
	if again, _ := reopen(t, store).View(); !reflect.DeepEqual(again, view) {
		t.Error("what is stored differs")
	}
	for c := range 5 {
		if got := (<-subs[0].Out).Revision; got != uint64(c+2) {
			t.Fatal("told out of order", got)
		}
	}
}

func change(t *testing.T, p *Page, sub *Sub, at uint64, ops ...op) (colabschema.AppliedChange, error) {
	t.Helper()
	p.mu.Lock()
	c := colabschema.PageChange{Number: p.now.writers[sub.Writer].Number + 1, Base: p.now.revision, Ops: ops}
	p.mu.Unlock()
	return p.Change(t.Context(), sub, c, attribution(at))
}

func TestDeletedAndReplacedTextComesBackForSevenDays(t *testing.T) {
	blocks := fourBlocks()
	card := paragraph("K", "")
	card["type"] = "card"
	delete(card, "text")
	blocks[blockID(10)] = card
	blocks[blockID(11)] = paragraph("V", "Inside")
	blocks[blockID(11)].(object)["parent"] = blockID(10)
	store, page := newPage(t, blocks, "a")
	sub, _, err := page.Join(t.Context(), "a", "", "a", true, 0, start)
	must(t, err)
	before, _ := page.View()

	_, err = change(t, page, sub, start, edit(object{"op": "delete", "id": blockID(10)}))
	must(t, err)
	view, _ := page.View()
	if len(view.Blocks) != 4 || page.page.Left.Blocks != 2 {
		t.Fatal("the card and its block did not leave", len(view.Blocks), page.page.Left)
	}
	page = reopen(t, store)
	if sub, _, err = page.Join(t.Context(), "a", "", "a", false, 0, start); err != nil {
		t.Fatal(err)
	}
	if _, err = change(t, page, sub, start+7*day+1, edit(object{"op": "restore", "id": blockID(10)})); err == nil {
		t.Fatal("it came back after its time")
	}
	_, err = change(t, page, sub, start+7*day, edit(object{"op": "restore", "id": blockID(10)}))
	must(t, err)
	if view, _ = page.View(); !reflect.DeepEqual(view.Blocks, before.Blocks) || page.page.Left.Blocks != 0 {
		t.Fatal("the card came back differently")
	}
}

// A page counts its deleted blocks in its limits, as it does today.
func TestDeletedBlocksCountInTheLimits(t *testing.T) {
	blocks := object{}
	for n := range 2047 {
		b := paragraph(fmt.Sprintf("a%dV", n), "x")
		if n >= 1000 {
			b["deleted"] = json.Number(num(start))
		}
		blocks[blockID(n)] = b
	}
	_, page := newPage(t, blocks, "a")
	sub, _, err := page.Join(t.Context(), "a", "", "a", true, 0, start)
	must(t, err)
	insert := func(n int, text string) error {
		_, err := change(t, page, sub, start, edit(object{"op": "insert", "id": blockID(n), "type": "paragraph", "text": text}))
		return err
	}
	must(t, insert(5000, "One more"))
	var refused *colabschema.BlockRefused
	if err = insert(5001, "Too many"); !errors.As(err, &refused) || refused.Code != "COLAB_CAPACITY" || !strings.Contains(refused.Reason, "2049 blocks") {
		t.Fatal(err)
	}
	_, err = change(t, page, sub, start, edit(object{"op": "delete", "id": blockID(0)}))
	must(t, err)
	if err = insert(5001, "Still too many"); !errors.As(err, &refused) {
		t.Fatal(err)
	}
	if _, revision := page.View(); revision != 3 || page.page.Left.Blocks != 1048 {
		t.Fatal(revision, page.page.Left)
	}
}

// The same holds while changes before it wait to be stored with it.
func TestWaitingChangesCountInTheLimits(t *testing.T) {
	blocks := object{}
	for n := range 64 {
		blocks[blockID(n)] = paragraph(fmt.Sprintf("a%dV", n), strings.Repeat("x", 64<<10-300))
	}
	_, page := newPage(t, blocks, "a")
	grow := func(from, to int) (ops []op) {
		for n := from; n < to; n++ {
			ops = append(ops, typed(blockID(n), step{Insert: strings.Repeat("y", 300)}))
		}
		return ops
	}
	var all []*waiting
	for n, ops := range [][]op{{edit(object{"op": "delete", "id": blockID(0)})}, grow(1, 11), grow(11, 51)} {
		sub, _, err := page.Join(t.Context(), "a", "", fmt.Sprint(n), true, 0, start)
		must(t, err)
		all = append(all, &waiting{ctx: t.Context(), from: sub, change: colabschema.PageChange{Number: 1, Base: 1, Ops: ops}, attribution: attribution(start), at: start})
	}
	page.together(all)
	var refused *colabschema.BlockRefused
	if all[0].err != nil || all[1].err != nil || !errors.As(all[2].err, &refused) || !strings.Contains(refused.Reason, "4 MiB") {
		t.Fatal(all[0].err, all[1].err, all[2].err)
	}
}

func TestAChangeThatIsTooOldIsRefused(t *testing.T) {
	fewChanges(t, 2)
	_, page := newPage(t, fourBlocks(), "a", "b")
	a, _, err := page.Join(t.Context(), "a", "", "a", true, 0, start)
	must(t, err)
	b, _, err := page.Join(t.Context(), "b", "", "b", true, 0, start)
	must(t, err)
	for range 3 {
		_, err = change(t, page, b, start, typed(blockID(0), step{Insert: "b"}))
		must(t, err)
	}
	for i, want := range []error{ErrTooOld, nil} {
		base := uint64(i + 1)
		_, err = page.Change(t.Context(), a, colabschema.PageChange{Number: 1, Base: base, Ops: []op{typed(blockID(0), step{Insert: "a"})}}, attribution(start))
		if !errors.Is(err, want) {
			t.Errorf("base %d: %v", base, err)
		}
	}
}

func TestOldChangesAreDropped(t *testing.T) {
	at := func(age uint64, bytes int) kept { return kept{at: 100*day - age, bytes: bytes} }
	for name, c := range map[string]struct {
		changes []kept
		want    int
	}{
		"few and old":         {slices.Repeat([]kept{at(6*day, 10)}, 150), 150},
		"older than the rest": {append(slices.Repeat([]kept{at(7*day+1, 10)}, 100), slices.Repeat([]kept{at(0, 10)}, 50)...), 50},
		"many of today":       {slices.Repeat([]kept{at(day, 100)}, 5000), 5000},
		"many of yesterday":   {slices.Repeat([]kept{at(day+1, 100)}, 5000), 200},
		"large ones of today": {slices.Repeat([]kept{at(0, 64<<10)}, 5000), 64},
		"one larger still":    {slices.Repeat([]kept{at(0, 5<<20)}, 3), 1},
		"more than 1 MiB":     {slices.Repeat([]kept{at(0, 1<<10)}, 5000), 1024},
	} {
		if got := len(trim(c.changes, 100*day)); got != c.want {
			t.Errorf("%s: %d are kept, want %d", name, got, c.want)
		}
	}
}

// typists is the owner's process in the next test: four people who type, and
// delete and restore blocks. It prints each letter after it was stored.
func typists(root, round string) {
	ctx := context.Background()
	key, err := pagestore.FindKeyFile(root, "space", func(string) string { return "" }, "/nonexistent")
	die(err)
	store, err := pagestore.Open(ctx, root, "space", key)
	die(err)
	page, err := open(ctx, store, alone{}, &gate{}, pageID)
	die(err)
	seed, err := strconv.Atoi(round)
	die(err)
	var out sync.Mutex
	for person := range 4 {
		sub, j, err := page.Join(ctx, "a", "", fmt.Sprint(round, "-", person), true, 0, start)
		die(err)
		go func() {
			for range sub.Out {
			}
		}()
		go func() {
			r := rand.New(rand.NewSource(int64(seed*10 + person)))
			for n := uint64(1); ; n++ {
				letter := string(rune(0x20000 + (seed*4+person)*1000 + int(n)))
				ops := []op{typed(blockID(r.Intn(4)), step{Insert: letter})}
				switch r.Intn(8) {
				case 0:
					ops = append(ops, edit(object{"op": "delete", "id": blockID(r.Intn(4))}))
				case 1, 2:
					ops = append(ops, edit(object{"op": "restore", "id": blockID(r.Intn(4))}))
				}
				_, err := page.Change(ctx, sub, colabschema.PageChange{Number: n, Base: j.Revision, Ops: ops}, attribution(start))
				die(err)
				out.Lock()
				fmt.Println(letter)
				out.Unlock()
			}
		}()
	}
	select {}
}

func die(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(3)
	}
}

// The owner's process is killed while everyone types, again and again. What it
// confirmed is there once, on the page or in a deleted block.
func TestAKilledOwnerLosesNothing(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	exe, err := os.Executable()
	must(t, err)
	root := filepath.Join(home, "data")
	store := openStore(t, root)
	fill(t, store, fourBlocks(), "a")
	must(t, store.Close())
	r := rand.New(rand.NewSource(8101))
	var confirmed []string
	rounds := runs(15)
	for round := range rounds {
		cmd := exec.CommandContext(t.Context(), exe, "__typists", root, fmt.Sprint(round))
		cmd.Env = []string{"HOME=" + home, "TMT_HOME=" + root, "PATH=", "LANG=C"}
		cmd.Stderr = os.Stderr
		pipe, err := cmd.StdoutPipe()
		must(t, err)
		must(t, clitest.Start(cmd))
		lines := bufio.NewScanner(pipe)
		stop := 5 + r.Intn(60)
		for n := 0; lines.Scan(); n++ {
			confirmed = append(confirmed, lines.Text())
			if n == stop {
				must(t, cmd.Process.Kill())
			}
		}
		if err = cmd.Wait(); cmd.ProcessState.ExitCode() != -1 {
			t.Fatal("the owner was not killed", err)
		}
	}
	page := reopen(t, openStore(t, root))
	visible, deleted := everything(t, page, start)
	for _, letter := range confirmed {
		if n := strings.Count(visible+deleted, letter); n != 1 {
			t.Fatalf("a confirmed letter is there %d times", n)
		}
	}
	t.Logf("%d kills, %d letters confirmed, %d of them in deleted blocks", rounds, len(confirmed), strings.Count(deleted, "")-1)
}

// The newest 200 changes can be large ones. Together they are never more than a
// page can hold, neither in memory nor in the store.
func TestLargeChangesAreNotAllKept(t *testing.T) {
	blocks := fourBlocks()
	for n := range 12 {
		blocks[blockID(10+n)] = paragraph(fmt.Sprintf("m%02d5", n), "")
	}
	store, page := newPage(t, blocks, "a", "b")
	a, _, err := page.Join(t.Context(), "a", "", "a", true, 0, start)
	must(t, err)
	b, _, err := page.Join(t.Context(), "b", "", "b", true, 0, start)
	must(t, err)
	const letters = 60 << 10 // of each block
	all := func(s step) (ops []op) {
		for n := range 12 {
			ops = append(ops, typed(blockID(10+n), s))
		}
		return ops
	}
	kept := func(p *Page) (size int) {
		for _, c := range p.now.changes {
			size += c.bytes
		}
		return size
	}
	for n := range 10 {
		_, err = change(t, page, b, start, all(step{Insert: strings.Repeat("b", letters)})...)
		must(t, err)
		_, err = change(t, page, b, start, all(step{Delete: letters})...)
		must(t, err)
		if size := kept(page); size > mostBytes || n > 6 && size < mostBytes-2*12*letters {
			t.Fatal(n, size)
		}
	}
	// Who was away for all of it gets the whole page. A change that was on its way
	// while the last one came is still taken.
	if _, joined := page.Watch(1); joined.Page == nil {
		t.Fatal(len(joined.Missed))
	}
	_, err = page.Change(t.Context(), a, colabschema.PageChange{Number: 1, Base: page.now.revision - 1, Ops: []op{typed(blockID(1), step{Insert: "a"})}}, attribution(start))
	must(t, err)
	if again := reopen(t, store); kept(again) != kept(page) || len(again.now.changes) != len(page.now.changes) {
		t.Fatal(kept(again), kept(page))
	}
}

func TestOwnerBuildsForWebAssembly(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	cmd := clitest.FixtureBuild(ctx, ".")
	cmd.Env = append(cmd.Env, "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building pageowner: %v\n%s", err, out)
	}
}

func TestPageWithoutWriteBack(t *testing.T) {
	store, _ := newPage(t, fourBlocks(), "laptop")
	set := NewSet(store, nil, nil, func(err error) { t.Error(err) })
	p, err := set.Open(t.Context(), pageID, time.UnixMilli(int64(start)))
	must(t, err)
	a := tab{Writer: "a"}
	sub := joinTab(t, p, "laptop", &a)
	typeAt(&a, 0, "A")
	first, _ := a.next()
	out := send(t, p, sub, &a)
	if set.IsUnwritten(pageID) {
		t.Fatal("unexpected write-back")
	}
	p, err = open(t.Context(), store, nil, &gate{}, pageID)
	must(t, err)
	sub, _, err = p.Join(t.Context(), "laptop", "", "a", false, 1, start)
	must(t, err)
	again, err := p.Change(t.Context(), sub, first, attribution(start))
	must(t, err)
	if again.Revision != out.Revision || pageText(p) != "AStart." || p.unwritten {
		t.Fatal("retry after loading", again, pageText(p), p.unwritten)
	}
}
