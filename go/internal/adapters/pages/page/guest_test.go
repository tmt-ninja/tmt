package page

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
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
	thread := Reference{Writer: guest.ID, Id: id(701)}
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
		"a missing thread":     {guest, GuestComment{Thread: &Reference{Writer: guest.ID, Id: id(799)}, Body: "x"}, ErrThreadNotFound},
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
	if got := c.Markdown(); strings.Count(got, "(guest, not the owner)") != 3 {
		t.Fatal(got)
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
	c := Conversations{Threads: []Thread{{Writer: writer, Id: id(6), Comments: []Comment{{Writer: writer, Id: id(7), Revision: "1", Sequence: "1", Body: "Yes", QuestionID: question}}}}}
	registry := []any{Object{"id": question, "state": "open"}}
	if _, pending := c.Questions(registry, map[string]bool{writer: false}); len(pending) != 1 {
		t.Fatal("a guest answered a question")
	}
}

func TestAGuestSeesThePagesCommentsAndNotChat(t *testing.T) {
	onBlock := Thread{Writer: id(4), Id: id(6), Anchor: BlockAnchor{Block: id(51)}, Status: Object{"actor": "agent"}, Notifications: []Object{{}},
		Comments: []Comment{{Writer: id(4), Id: id(7), Body: "Look", Attachments: []CommentAttachment{{Id: id(60), Name: "plan.pdf"}}}, {Writer: id(4), Id: id(8), Body: "Taken back", Deleted: true}}}
	chat := Thread{Writer: id(4), Id: id(4), Comments: []Comment{{Body: "Private"}}}
	deleted := onBlock
	deleted.Id, deleted.Deleted = id(9), true
	ofTopic := Thread{Writer: id(4), Id: colabschema.TopicChatID(id(4), id(51)), Anchor: BlockAnchor{Block: id(51)}, Comments: []Comment{{Body: "Private"}}}
	got := Conversations{Threads: []Thread{onBlock, chat, deleted, ofTopic}}.GuestThreads()
	raw, err := json.Marshal(got)
	check(t, err)
	if len(got) != 1 || strings.Contains(string(raw), "Private") || strings.Contains(string(raw), "Taken back") || strings.Contains(string(raw), "plan.pdf") || strings.Contains(string(raw), "agent") {
		t.Fatalf("%s", raw)
	}
	if onBlock.Status == nil || len(onBlock.Comments[0].Attachments) != 1 {
		t.Fatal("the owner's view changed")
	}
}

func TestAGuestSeesWhatAgentsAnsweredInTheComments(t *testing.T) {
	thread := func(n int, anchor any, deleted bool) Thread {
		return Thread{Writer: id(4), Id: id(n), Anchor: anchor, Deleted: deleted, Comments: []Comment{{Id: id(7)}, {Id: id(10), Deleted: true}}}
	}
	ask := func(op, thread int, reply *Reply) Ask {
		return Ask{Writer: id(4), OperationID: id(op), Thread: id(thread), MessageIDs: []string{id(7)}, AgentName: "helper", Agent: "agent-id", Machine: "machine-id", Message: "The prompt", IssuedAt: 5, Reply: reply}
	}
	unsaid := ask(24, 6, &Reply{Body: "To a deleted comment"})
	unsaid.MessageIDs = []string{id(10)}
	c := Conversations{
		Threads: []Thread{thread(6, BlockAnchor{Block: id(51)}, false), thread(8, nil, false), thread(9, BlockAnchor{Block: id(51)}, true)},
		Asks: []Ask{ask(20, 6, &Reply{RequestID: "request-id", AgentID: "agent-id", Body: "Done"}), ask(21, 6, nil),
			ask(22, 8, &Reply{Body: "In Chat"}), ask(23, 9, &Reply{Body: "Deleted"}), unsaid},
	}
	raw, err := json.Marshal(c.GuestReplies())
	check(t, err)
	want := fmt.Sprintf(`[{"writer":%q,"id":%q,"thread":%q,"messageIds":[%q],"agentName":"helper","at":"5","body":"Done"}]`, id(4), id(20), id(6), id(7))
	if string(raw) != want {
		t.Fatalf("got %s, want %s", raw, want)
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
