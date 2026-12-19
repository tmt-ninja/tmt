package proof

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// The cases of gui-codex-opt's reviews on #8101.

func reviewPage(t *testing.T, devices ...string) (*Store, *Page) {
	t.Helper()
	store, err := openStore(t.Context(), filepath.Join(t.TempDir(), "p.db"), "OFF")
	must(t, err)
	t.Cleanup(func() { store.Close() })
	must(t, store.Create(t.Context(), "p", fourBlocks(), devices...))
	page, err := Open(t.Context(), store, "p")
	must(t, err)
	return store, page
}

func joinTab(t *testing.T, p *Page, device string, tab *Tab) *Sub {
	t.Helper()
	sub, joined, err := p.Join(t.Context(), device, tab.Writer, !tab.Met, tab.Rev)
	must(t, err)
	must(t, tab.Rejoin(joined, tab.Writer+"'"))
	if !tab.Met {
		return joinTab(t, p, device, tab)
	}
	return sub
}

func typeAt(tab *Tab, at int, letters string) {
	tab.Type(Op{ID: blockID(0), Text: Delta{}.add(Step{Keep: at}).add(Step{Insert: letters})})
}

func sendNext(t *testing.T, p *Page, sub *Sub, tab *Tab) {
	t.Helper()
	c, ok := tab.Next()
	if !ok {
		t.Fatal("nothing to send")
	}
	_, err := p.Change(t.Context(), sub, c, 0)
	must(t, err)
}

func news(t *testing.T, sub *Sub, tab *Tab) {
	t.Helper()
	for len(sub.Out) > 0 {
		must(t, tab.Take(<-sub.Out))
	}
}

func pageText(p *Page) string { view, _ := p.View(); return shown(view, blockID(0), nil) }

func TestTwoTabsOfOneDeviceBothKeepTheirFirstChange(t *testing.T) {
	_, page := reviewPage(t, "laptop")
	a, b := Tab{Writer: "a"}, Tab{Writer: "b"}
	subA, subB := joinTab(t, page, "laptop", &a), joinTab(t, page, "laptop", &b)
	typeAt(&a, 0, "A")
	typeAt(&b, 6, "B")
	sendNext(t, page, subA, &a)
	sendNext(t, page, subB, &b)
	if got := pageText(page); got != "AStart.B" {
		t.Fatal(got)
	}
	// The same number with other content is refused, not taken for a repeat.
	news(t, subA, &a)
	_, err := page.Change(t.Context(), subA, Change{Seq: 1, Base: 1, Ops: []Op{{ID: blockID(0), Text: Delta{{Insert: "Z"}}}}}, 0)
	if !errors.Is(err, ErrOther) {
		t.Fatal(err)
	}
}

// Both write the same letter at the same place, one of them away for long.
func TestTheSameLetterFromTwoPeopleIsNeverTakenForOne(t *testing.T) {
	for _, reopen := range []bool{false, true} {
		for _, evict := range []bool{false, true} {
			store, page := reviewPage(t, "a", "b", "c")
			a, b, c := Tab{Writer: "a"}, Tab{Writer: "b"}, Tab{Writer: "c"}
			joinTab(t, page, "a", &a)
			subB, subC := joinTab(t, page, "b", &b), joinTab(t, page, "c", &c)
			typeAt(&a, 0, "x")
			typeAt(&b, 0, "x")
			a.Next() // on its way when the connection breaks
			sendNext(t, page, subB, &b)
			if evict {
				for n := range 1100 {
					_, err := page.Change(t.Context(), subC, Change{Seq: uint64(n + 1), Base: uint64(n + 2), Ops: []Op{{ID: blockID(1), Text: Delta{{Insert: "c"}}}}}, 0)
					must(t, err)
					<-subC.Out
				}
			}
			if reopen {
				var err error
				page, err = Open(t.Context(), store, "p")
				must(t, err)
			}
			a = Load(a.Save())
			subA := joinTab(t, page, "a", &a)
			a = Load(a.Save()) // the draft outlives another reload
			if !evict {
				sendNext(t, page, subA, &a)
			}
			onPage := strings.Count(pageText(page), "x")
			kept := 0
			for _, d := range a.Drafts {
				kept += strings.Count(d.Shown, "x") - strings.Count(d.From, "x")
			}
			if onPage+kept != 2 || evict != (kept == 1) {
				t.Fatalf("reopen %v, evict %v: %d on the page, %d kept", reopen, evict, onPage, kept)
			}
		}
	}
}

// Stored, the answer lost, someone else writes, two reloads, and more typing.
func TestARetryAfterReloadsAppliesOnce(t *testing.T) {
	_, page := reviewPage(t, "a", "b")
	a, b := Tab{Writer: "a"}, Tab{Writer: "b"}
	subA, subB := joinTab(t, page, "a", &a), joinTab(t, page, "b", &b)
	typeAt(&a, 0, "one ")
	a.Next()
	typeAt(&a, 4, "two ") // typed while the first is on its way
	sendNext(t, page, subA, &a)
	news(t, subB, &b)
	typeAt(&b, len("one Start."), " end")
	sendNext(t, page, subB, &b)
	for range 2 {
		a = Load(a.Save())
	}
	subA = joinTab(t, page, "a", &a)
	if a.Sending() || a.Seq != 1 {
		t.Fatal("the stored change is not recognized")
	}
	sendNext(t, page, subA, &a)
	if got := pageText(page); got != "one two Start. end" || len(a.Drafts) > 0 {
		t.Fatal(got, a.Drafts)
	}
}

// The owner has forgotten the writer: nobody knows what was stored, so the tab
// keeps its typing for the person and goes on under a new name.
func TestAForgottenWriterKeepsItsTyping(t *testing.T) {
	defer func(n uint64) { Kept = n }(Kept)
	Kept = 2
	store, page := reviewPage(t, "a", "b")
	a, b := Tab{Writer: "a"}, Tab{Writer: "b"}
	sub, subB := joinTab(t, page, "a", &a), joinTab(t, page, "b", &b)
	typeAt(&a, 0, "late ")
	sendNext(t, page, sub, &a)
	for range 4 {
		news(t, subB, &b)
		b.Type(Op{ID: blockID(1), Text: Delta{{Insert: "b"}}})
		sendNext(t, page, subB, &b)
	}
	must(t, store.forget(t.Context(), "p", "a"))
	page, err := Open(t.Context(), store, "p")
	must(t, err)
	sub = joinTab(t, page, "a", &a)
	if len(a.Drafts) != 1 || a.Drafts[0].Shown != "late Start." || a.Sending() || a.Writer == "a" {
		t.Fatalf("%+v", a)
	}
	typeAt(&a, 0, "new ")
	sendNext(t, page, sub, &a)
	if got := pageText(page); strings.Count(got, "late") != 1 || strings.Count(got, "new") != 1 {
		t.Fatal(got)
	}
}

// Typing into a block that was deleted meanwhile is kept for the person too.
func TestTypingIntoABlockDeletedMeanwhileIsKept(t *testing.T) {
	defer func(n uint64) { Kept = n }(Kept)
	Kept = 2
	_, page := reviewPage(t, "a", "b")
	a, b := Tab{Writer: "a"}, Tab{Writer: "b"}
	joinTab(t, page, "a", &a)
	subB := joinTab(t, page, "b", &b)
	typeAt(&a, 0, "mine ")
	b.Type(Op{ID: blockID(0), Block: object{"op": "delete", "id": blockID(0)}})
	sendNext(t, page, subB, &b)
	for range 4 {
		news(t, subB, &b)
		b.Type(Op{ID: blockID(1), Text: Delta{{Insert: "b"}}})
		sendNext(t, page, subB, &b)
	}
	joinTab(t, page, "a", &a)
	if len(a.Drafts) != 1 || a.Drafts[0].Shown != "mine Start." {
		t.Fatalf("%+v", a.Drafts)
	}
}

// Three changes meet in the one stored order. The text differs between orders,
// and never between people.
func TestTheStoredOrderDecides(t *testing.T) {
	changes := []Op{
		{ID: blockID(0), Text: Delta{{Keep: 1}, {Insert: "a"}}},
		{ID: blockID(0), Text: Delta{{Insert: "b"}}},
		{ID: blockID(0), Text: Delta{{Delete: 1}}},
	}
	for want, order := range map[string][]int{"abtart.": {2, 0, 1}, "batart.": {0, 1, 2}} {
		_, page := reviewPage(t, "a", "b", "c")
		names := []string{"a", "b", "c"}
		tabs, subs := make([]Tab, 3), make([]*Sub, 3)
		for i, name := range names {
			tabs[i] = Tab{Writer: name}
			subs[i] = joinTab(t, page, name, &tabs[i])
			tabs[i].Type(changes[i])
		}
		for _, i := range order {
			sendNext(t, page, subs[i], &tabs[i])
		}
		for i := range tabs {
			news(t, subs[i], &tabs[i])
			if got := tabs[i].Text(blockID(0)); got != want {
				t.Fatalf("order %v: %s sees %q, want %q", order, names[i], got, want)
			}
		}
	}
}

// A sealed row says nothing, and does not open in another place.
func TestSealedRowsKeepTheirPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), "p.db")
	store, err := OpenSafe(t.Context(), path, [32]byte{1})
	must(t, err)
	defer store.Close()
	must(t, store.Create(t.Context(), "p", fourBlocks(), "a"))
	var sync, full int
	must(t, store.db.QueryRowContext(t.Context(), "SELECT count(*) FROM blocks WHERE instr(value,'Start')>0").Scan(&sync))
	must(t, store.db.QueryRowContext(t.Context(), "PRAGMA fullfsync").Scan(&full))
	if sync != 0 || full != 1 {
		t.Fatal("readable rows", sync, "full", full)
	}
	if _, err = Open(t.Context(), store, "p"); err != nil {
		t.Fatal(err)
	}
	_, err = store.db.ExecContext(t.Context(), "UPDATE blocks SET value=(SELECT value FROM blocks WHERE id=?1) WHERE id=?2", blockID(0), blockID(1))
	must(t, err)
	if _, err = Open(t.Context(), store, "p"); err == nil {
		t.Fatal("a row opened in another place")
	}
	other, err := OpenSafe(t.Context(), path, [32]byte{2})
	must(t, err)
	defer other.Close()
	if _, err = Open(t.Context(), other, "p"); err == nil {
		t.Fatal("the wrong key opened the page")
	}
}

// What was sent before the tab came back must not arrive after it did.
func TestAChangeFromTheFormerConnectionIsRefused(t *testing.T) {
	_, page := reviewPage(t, "a", "b")
	a, b := Tab{Writer: "a"}, Tab{Writer: "b"}
	former, subB := joinTab(t, page, "a", &a), joinTab(t, page, "b", &b)
	typeAt(&a, 0, "once ")
	late, _ := a.Next() // still somewhere on the network
	typeAt(&b, 6, " b")
	sendNext(t, page, subB, &b)
	sub := joinTab(t, page, "a", &a)
	if _, err := page.Change(t.Context(), former, late, 0); !errors.Is(err, ErrClosed) {
		t.Fatal("a change from before", err)
	}
	sendNext(t, page, sub, &a)
	if got := pageText(page); got != "once Start. b" {
		t.Fatal(got)
	}
}
