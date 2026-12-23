package page

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func (f *fixture) comment(t *testing.T, w Writer, c GuestComment, n int) error {
	t.Helper()
	v, err := f.Read(t.Context(), id(50))
	check(t, err)
	p, err := f.PrepareGuestComment(t.Context(), v, w, "Sam", id(600+n), [2]string{id(700 + n), id(800 + n)}, c, 1000)
	if err != nil {
		return err
	}
	f.commit(t, p, colabstore.New)
	return nil
}

func TestAGuestCommentsInAStreamOfTheirOwn(t *testing.T) {
	f := setup(t)
	block := id(51)
	text := Object{"s": "Hello", "marks": []any{}}
	check(t, f.Create(t.Context(), id(50), f.other, Object{"meta": Object{"title": "Shared", "pageType": "blocks"}, "html": "",
		"blocks": Object{block: Object{"type": "paragraph", "parent": "root", "pos": "V", "props": Object{}, "text": text}}}))
	guest, err := f.GuestWriter(t.Context(), id(90))
	check(t, err)
	if again, err := f.GuestWriter(t.Context(), id(90)); err != nil || again != guest {
		t.Fatal(again.ID, err)
	}
	local, _, err := f.Store.LocalWriter(t.Context(), f.Key)
	check(t, err)
	kim, err := f.GuestWriter(t.Context(), id(91))
	check(t, err)
	if guest.ID == local || guest.ID == kim.ID || guest.Seed == kim.Seed {
		t.Fatal("writers are shared")
	}

	check(t, f.comment(t, guest, GuestComment{Block: block, Quote: &Quote{Exact: "Hello"}, Body: "Is this right?"}, 1))
	thread := Reference{guest.ID, id(701)}
	check(t, f.comment(t, guest, GuestComment{Thread: &thread, Body: "One more thing"}, 2))
	check(t, f.comment(t, guest, GuestComment{Message: id(802), Revision: "1", Body: "One more thing."}, 3))
	check(t, f.comment(t, guest, GuestComment{Message: id(801), Revision: "1", Delete: true}, 4))
	for name, c := range map[string]struct {
		w    Writer
		c    GuestComment
		want error
	}{
		"empty":                {guest, GuestComment{Block: block}, ErrInvalid},
		"a missing block":      {guest, GuestComment{Block: id(52), Body: "x"}, ErrThreadNotFound},
		"a missing thread":     {guest, GuestComment{Thread: &Reference{guest.ID, id(799)}, Body: "x"}, ErrThreadNotFound},
		"both places":          {guest, GuestComment{Thread: &thread, Block: block, Body: "x"}, ErrInvalid},
		"an older revision":    {guest, GuestComment{Message: id(802), Revision: "1", Body: "x"}, colabstore.ErrConflict},
		"a deleted comment":    {guest, GuestComment{Message: id(801), Revision: "2", Body: "x"}, ErrThreadNotFound},
		"someone else's words": {kim, GuestComment{Message: id(802), Revision: "2", Body: "x"}, ErrThreadNotFound},
		"a body over the size": {guest, GuestComment{Block: block, Body: strings.Repeat("x", 16<<10+1)}, ErrInvalid},
		"an owner's writer":    {f.other, GuestComment{Block: block, Body: "x"}, colabstore.ErrDenied},
	} {
		if err := f.comment(t, c.w, c.c, 9); !errors.Is(err, c.want) {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}

	v, err := f.Read(t.Context(), id(50))
	check(t, err)
	c := v.Conversations()
	if len(c.Threads) != 1 || !c.Threads[0].Guest || len(c.Threads[0].Comments) != 2 || !c.Threads[0].Comments[1].Guest || c.Threads[0].Comments[1].Body != "One more thing." {
		t.Fatalf("%+v", c.Threads)
	}
	if raw, _ := json.Marshal(c.Threads[0]); !strings.Contains(string(raw), `"guest":true`) {
		t.Fatalf("%s", raw)
	}
	if v.ownerDevice(guest.ID) || !v.ownerDevice(f.other.ID) {
		t.Fatal("the guest's writer reads as the owner's")
	}
	// It is not taken for the owner's either when something else signs with it.
	if _, _, err = f.PrepareStatus(t.Context(), v, guest, id(610), StatusEdit{Thread: id(701), ActionID: id(611), At: "1000", Resolved: true}); err == nil {
		t.Fatal("a guest resolved a thread")
	}
}

func TestAnAnswerInAGuestsStreamDoesNotCount(t *testing.T) {
	writer, question := id(5), "q-1"
	c := Conversations{Threads: []Thread{{Writer: writer, Id: id(6), Comments: []Comment{{Writer: writer, Id: id(7), Revision: "1", Sequence: "1", Body: "Yes", QuestionID: question}}}}, Asks: []Ask{{Writer: writer}, {Writer: id(8)}}}
	registry := []any{Object{"id": question, "state": "open"}}
	if _, pending := c.Questions(registry, map[string]bool{writer: false}); len(pending) != 1 {
		t.Fatal("a guest answered a question")
	}
	c.markGuests(map[string]bool{writer: true})
	if len(c.Asks) != 1 || c.Asks[0].Writer != id(8) {
		t.Fatalf("%+v", c.Asks)
	}
}

func TestAGuestSeesThePagesCommentsAndNotChat(t *testing.T) {
	onBlock := Thread{Writer: id(4), Id: id(6), Anchor: BlockAnchor{Block: id(51)}, Status: Object{"actor": "agent"}, Notifications: []Object{{}},
		Comments: []Comment{{Writer: id(4), Id: id(7), Body: "Look", Attachments: []CommentAttachment{{Id: id(60), Name: "plan.pdf"}}}}}
	chat := Thread{Writer: id(4), Id: id(4), Comments: []Comment{{Body: "Private"}}}
	deleted := onBlock
	deleted.Id, deleted.Deleted = id(9), true
	got := Conversations{Threads: []Thread{onBlock, chat, deleted}}.GuestThreads()
	raw, err := json.Marshal(got)
	check(t, err)
	if len(got) != 1 || strings.Contains(string(raw), "Private") || strings.Contains(string(raw), "plan.pdf") || strings.Contains(string(raw), "agent") {
		t.Fatalf("%s", raw)
	}
	if onBlock.Status == nil || len(onBlock.Comments[0].Attachments) != 1 {
		t.Fatal("the owner's view changed")
	}
}

func TestAGuestsKeyHasItsOwnLabel(t *testing.T) {
	seed, space := [32]byte{1}, "sp_test"
	id1, sign1, enc1, err := colabmodel.GuestWriter(seed, space, id(90))
	check(t, err)
	id2, sign2, enc2, err := colabmodel.LocalWriter(seed, space)
	check(t, err)
	if id1 == id2 || sign1 == sign2 || enc1 == enc2 {
		t.Fatal("a guest's key is the CLI's")
	}
	if _, _, _, err = colabmodel.GuestWriter(seed, space, ""); err == nil {
		t.Fatal("a key for nobody")
	}
}
