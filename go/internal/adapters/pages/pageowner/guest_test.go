package pageowner

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

const (
	guestMember = "20000000-0000-4000-8000-000000000001"
	guestDevice = "30000000-0000-4000-8000-000000000001"
	guestTab    = "40000000-0000-4000-8000-000000000001"
	ownerTab    = "40000000-0000-4000-8000-000000000002"
)

type guestPage struct {
	*testing.T
	store        *pagestore.Store
	page         *Page
	guest, owner *Sub
	numbers      map[*Sub]uint64
}

func attr(at uint64) object {
	return object{"writerId": "10000000-0000-4000-8000-00000000aaaa", "timeMs": json.Number(num(at))}
}

func withGuest(t *testing.T, blocks object) *guestPage {
	t.Helper()
	store, page := newPage(t, blocks, "laptop")
	g := &guestPage{T: t, store: store, page: page, numbers: map[*Sub]uint64{}}
	must(t, store.AllowGuests(t.Context()))
	must(t, store.InviteGuest(t.Context(), pagestore.Guest{Member: guestMember, Page: pageID, Name: "Sam", Invite: "i", Expires: start + day, Invited: start}))
	must(t, store.AdmitGuest(t.Context(), guestMember, pageID, pagestore.GuestDevice{ID: guestDevice, Revision: 1}, start))
	var err error
	g.owner, _, err = page.Join(t.Context(), "laptop", "Laptop", ownerTab, true, 0, start)
	must(t, err)
	g.join()
	return g
}

func (g *guestPage) join() Joined {
	g.Helper()
	var j Joined
	g.guest, j = g.joinAs(guestMember, "Sam", guestTab)
	return j
}

func (g *guestPage) joinAs(person, name, writer string) (*Sub, Joined) {
	g.Helper()
	s, j, err := g.page.JoinGuest(g.Context(), guestMember, guestDevice, person, name, writer, true, start)
	must(g, err)
	g.numbers[s] = j.Last
	return s, j
}

func (g *guestPage) change(from *Sub, ops ...colabschema.PageOp) error {
	g.Helper()
	_, revision := g.page.View()
	_, err := g.page.Change(g.Context(), from, colabschema.PageChange{Number: g.numbers[from] + 1, Base: revision, Ops: ops}, attr(start))
	if err == nil {
		g.numbers[from]++
	}
	return err
}

func blockOps(ops ...any) colabschema.PageOp {
	return colabschema.PageOp{Edit: object{"kind": "blocks", "body": object{"ops": ops}}}
}

func (g *guestPage) refused(what string, ops ...any) {
	g.Helper()
	before, revision := g.page.View()
	var refused *colabschema.BlockRefused
	if err := g.change(g.guest, blockOps(ops...)); !errors.As(err, &refused) || refused.Code != "COLAB_GUEST" {
		g.Errorf("%s: got %v", what, err)
	}
	if after, now := g.page.View(); now != revision || len(after.Blocks) != len(before.Blocks) {
		g.Errorf("%s changed the page", what)
	}
}

// inside is one block of each kind that a guest may only move, the last one in
// a card.
func inside() object {
	blocks := fourBlocks()
	blocks[blockID(10)] = object{"type": "mockup", "parent": "root", "pos": "m", "props": object{"markup": "<p>Sketch</p>"}}
	blocks[blockID(11)] = object{"type": "question", "parent": "root", "pos": "n", "props": object{"description": "Why it matters", "kind": "short"}, "text": object{"s": "Ship it?", "marks": []any{}}}
	blocks[blockID(12)] = object{"type": "work-bundle", "parent": "root", "pos": "o", "props": object{"page": "10000000-0000-4000-8000-000000008888"}}
	blocks[blockID(13)] = object{"type": "card", "parent": "root", "pos": "p", "props": object{}}
	blocks[blockID(14)] = object{"type": "mockup", "parent": blockID(13), "pos": "a", "props": object{"markup": "<p>Inner</p>"}}
	return blocks
}

func TestAGuestEditsThePage(t *testing.T) {
	g := withGuest(t, fourBlocks())
	must(t, g.change(g.guest, colabschema.PageOp{ID: blockID(0), Text: colabschema.Delta{{Insert: "Hi. "}}}))
	must(t, g.change(g.guest, blockOps(object{"op": "insert", "id": blockID(5), "type": "todo", "parent": "root", "text": "New"})))
	must(t, g.change(g.guest, blockOps(object{"op": "delete", "id": blockID(1)})))
	must(t, g.change(g.guest, blockOps(object{"op": "restore", "id": blockID(1)}))) // their own Undo
	if now, _ := g.page.View(); letters(now.Blocks[blockID(0)].(object)) != "Hi. Start." || now.Blocks[blockID(1)] == nil || now.Blocks[blockID(5)] == nil {
		t.Fatalf("%v", now.Blocks)
	}
	list, err := g.page.EarlierTexts(t.Context(), g.owner, blockID(0), start)
	must(t, err)
	if len(list) != 0 { // nothing was taken away
		t.Fatalf("%+v", list)
	}
}

func TestAGuestOnlyMovesWhatRunsOrDecides(t *testing.T) {
	g := withGuest(t, inside())
	for n, name := range map[int]string{10: "mockup", 11: "question", 12: "work-bundle"} {
		id := blockID(n)
		must(t, g.change(g.guest, blockOps(object{"op": "move", "id": id, "parent": "root", "after": blockID(0)})))
		g.refused(name+" deleted", object{"op": "delete", "id": id})
	}
	g.refused("a card with HTML deleted", object{"op": "delete", "id": blockID(13)})
	g.refused("HTML changed", object{"op": "props", "id": blockID(10), "set": object{"markup": "<script>1</script>"}})
	g.refused("HTML added", object{"op": "insert", "id": blockID(20), "type": "mockup", "parent": "root", "props": object{"markup": "<p>New</p>"}})
	g.refused("a question changed", object{"op": "props", "id": blockID(11), "set": object{"description": "Other"}})
	g.refused("a question asked again", object{"op": "reask", "id": blockID(11), "text": "Again?"})
	g.refused("a question added", object{"op": "insert", "id": blockID(21), "type": "question", "parent": "root", "text": "New?", "props": object{"description": "d", "kind": "short"}})
	g.refused("a work item changed", object{"op": "props", "id": blockID(12), "set": object{"page": "10000000-0000-4000-8000-000000007777"}})
	if err := g.change(g.guest, colabschema.PageOp{ID: blockID(11), Text: colabschema.Delta{{Insert: "Do not s"}}}); err == nil {
		t.Error("a guest typed into a question")
	}
	must(t, g.change(g.owner, blockOps(object{"op": "delete", "id": blockID(10)}))) // the owner may
}

func TestAGuestBringsBackOnlyWhatTheyDeleted(t *testing.T) {
	g := withGuest(t, fourBlocks())
	must(t, g.change(g.owner, blockOps(object{"op": "delete", "id": blockID(2)})))
	g.refused("the owner's deleted block", object{"op": "restore", "id": blockID(2)})
	if _, err := g.page.EarlierTexts(t.Context(), g.guest, blockID(0), start); !errors.Is(err, ErrDenied) {
		t.Error(err)
	}
	if _, err := g.page.RemovedBlocks(t.Context(), g.guest, start); !errors.Is(err, ErrDenied) {
		t.Error(err)
	}
}

// Everybody at one address is one member. Their name tells nobody apart, and
// whoever has no identity is nobody.
func TestADeletedBlockComesBackOnlyForThePersonWhoDeletedIt(t *testing.T) {
	const first, second = "50000000-0000-4000-8000-000000000001", "50000000-0000-4000-8000-000000000002"
	tab := func(n string) string { return guestTab[:35] + n }
	del, restore := object{"op": "delete", "id": blockID(1)}, object{"op": "restore", "id": blockID(1)}
	for _, v := range []struct{ what, person, name, other, otherName string }{
		{"no names", first, "", second, ""},
		{"one name", first, "Sam", second, "Sam"},
		{"two names", first, "Sam", second, "Kim"},
		{"the other has no identity", first, "", "", ""},
	} {
		t.Run(v.what, func(t *testing.T) {
			g := withGuest(t, fourBlocks())
			mine, _ := g.joinAs(v.person, v.name, tab("3"))
			must(t, g.change(mine, blockOps(del)))
			g.guest, _ = g.joinAs(v.other, v.otherName, tab("4"))
			g.refused("another person's deleted block", restore)
			g.page = reopen(t, g.store) // what was stored decides, in a new tab too
			mine, _ = g.joinAs(v.person, v.name, tab("5"))
			must(t, g.change(mine, blockOps(restore)))
		})
	}
	t.Run("nobody has an identity", func(t *testing.T) {
		g := withGuest(t, fourBlocks())
		mine, _ := g.joinAs("", "", tab("3"))
		must(t, g.change(mine, blockOps(del)))
		g.guest = mine
		g.refused("a block that nobody deleted", restore)
	})
	t.Run("the owner", func(t *testing.T) {
		g := withGuest(t, fourBlocks())
		mine, _ := g.joinAs(first, "", tab("3"))
		must(t, g.change(mine, blockOps(del)))
		list, err := g.page.RemovedBlocks(t.Context(), g.owner, start)
		must(t, err)
		if raw, _ := json.Marshal(list); len(list) != 1 || strings.Contains(string(raw), `"who"`) || strings.Contains(string(raw), first) {
			t.Fatalf("%s", raw) // nobody has a name to show
		}
		must(t, g.change(g.owner, blockOps(restore)))
	})
}

func TestAGuestGetsThePageAndNothingBeside(t *testing.T) {
	g := withGuest(t, fourBlocks())
	g.page.now.Meta["pageState"] = "in-progress"
	must(t, g.change(g.owner, blockOps(object{"op": "delete", "id": blockID(3)})))
	j := g.join()
	if j.Missed != nil || j.Page == nil || j.Page.Blocks[blockID(3)] != nil {
		t.Fatalf("%+v", j)
	}
	if raw, _ := json.Marshal(j.Page.Meta); string(raw) != `{"pageType":"blocks","title":"Page"}` {
		t.Fatalf("%s", raw)
	}
	title := func(s string) colabschema.PageOp {
		return colabschema.PageOp{Edit: object{"kind": "title", "action": "page.title", "body": object{"title": s}}}
	}
	must(t, g.change(g.owner, title("New")))
	c := <-g.guest.Out
	if raw, _ := json.Marshal(c); strings.Contains(string(raw), "in-progress") || !strings.Contains(string(raw), `"title":"New"`) {
		t.Fatalf("%s", raw)
	}
	must(t, g.change(g.guest, title("Newer")))
}

func TestARemovedGuestChangesNothing(t *testing.T) {
	g := withGuest(t, fourBlocks())
	typed := colabschema.PageOp{ID: blockID(0), Text: colabschema.Delta{{Insert: "x"}}}
	must(t, g.store.RemoveGuest(t.Context(), pageID, guestMember, start))
	if err := g.change(g.guest, typed); !errors.Is(err, ErrDenied) { // before the connection ended
		t.Fatal(err)
	}
	g.page.EndGuest(guestMember)
	if err := g.change(g.guest, typed); !errors.Is(err, ErrClosed) || !g.page.Ended(g.guest) {
		t.Fatal(err)
	}
	must(t, g.change(g.owner, typed))
	again := reopen(t, g.store)
	if _, _, err := again.JoinGuest(t.Context(), guestMember, guestDevice, guestMember, "Sam", ownerTab[:35]+"9", true, start); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
	if now, _ := again.View(); !slices.Equal([]rune(letters(now.Blocks[blockID(0)].(object))), []rune("xStart.")) {
		t.Fatal(now.Blocks[blockID(0)])
	}
}

func TestAGuestLearnsOfAFileWhenABlockShowsIt(t *testing.T) {
	g := withGuest(t, fourBlocks())
	const file = "10000000-0000-4000-8000-0000000000f1"
	g.page.now.Meta["attachments"] = []any{object{"attachmentId": file, "filename": "notes.txt"}}
	change := func(ops ...colabschema.AppliedOp) string {
		raw, err := json.Marshal(g.page.guestChange(g.guest, colabschema.AppliedChange{Ops: ops}))
		must(t, err)
		return string(raw)
	}
	if got := change(colabschema.AppliedOp{ID: metaPart, Put: g.page.now.Meta}, colabschema.AppliedOp{ID: htmlPart, Put: "<p>From before</p>"}); strings.Contains(got, "put") {
		t.Fatal(got)
	}
	shown := object{"type": "image", "parent": "root", "pos": "z", "props": object{"variant": "file", "files": []any{object{"name": "notes.txt", "href": "colab-attachment:" + file}}}}
	g.page.now.Blocks[blockID(9)] = shown
	if got := change(colabschema.AppliedOp{ID: blockID(9), Put: shown}); !strings.Contains(got, `"filename":"notes.txt"`) {
		t.Fatal(got)
	}
	if got := change(); strings.Contains(got, "notes.txt") {
		t.Fatal("told twice", got)
	}
}

// Only who made an edit hears what became of it.
func TestAnEditAnswersWhatWasNotTaken(t *testing.T) {
	g := withGuest(t, object{blockID(1): paragraph("a", "one two")})
	must(t, g.change(g.owner, blockOps(object{"op": "text", "id": blockID(1), "base": "one two", "set": "one 2"})))
	made := blockID(9)
	_, revision := g.page.View()
	c := colabschema.PageChange{Number: 1, Base: revision, Ops: []colabschema.PageOp{
		blockOps(object{"op": "insert", "id": made, "type": "paragraph", "text": "New"}),
		// It was written on the text before the owner's change, at the same place.
		blockOps(object{"op": "text", "id": blockID(1), "base": "one two", "set": "one three"}),
	}}
	out, receipt, err := g.page.Edit(t.Context(), g.guest, c, attr(start))
	must(t, err)
	if len(receipt.Ops) != 2 || receipt.Ops[0]["id"] != made || receipt.Ops[1]["id"] != blockID(1) {
		t.Fatal(receipt.Ops)
	}
	if len(receipt.Dropped) == 0 || receipt.Dropped[0]["id"] != blockID(1) || receipt.Dropped[0]["text"] == "" {
		t.Fatal(receipt.Dropped)
	}
	if raw, err := json.Marshal(out); err != nil || strings.Contains(string(raw), "roppedHunks") {
		t.Fatal(string(raw), err)
	}
	// A repeat stores nothing again and has no receipt.
	again, receipt, err := g.page.Edit(t.Context(), g.guest, c, attr(start))
	if err != nil || again.Revision != out.Revision || len(receipt.Ops)+len(receipt.Dropped) != 0 {
		t.Fatal(again, receipt, err)
	}
}
