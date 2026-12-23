package page

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// GuestComment is the only thing that a guest writes beside the page: a new
// comment, on a block or in a thread, or a change of one of their own. The hub
// makes the record, so nothing else can be in it.
type GuestComment struct {
	// Thread is the one it answers. Without it, Block has the new thread, and
	// Quote the words in it.
	Thread *Reference `json:"thread,omitempty"`
	Block  string     `json:"block,omitempty"`
	Quote  *Quote     `json:"quote,omitempty"`
	// Message and Revision name an own comment as it was when it was changed.
	Message  string `json:"message,omitempty"`
	Revision string `json:"revision,omitempty"`
	Delete   bool   `json:"delete,omitempty"`
	Body     string `json:"body,omitempty"`
}

// PrepareGuestComment makes a guest's comment, signed by their writer w. ids
// are the new thread's and the new comment's.
func (o *Owner) PrepareGuestComment(ctx context.Context, v *View, w Writer, name, op string, ids [2]string, c GuestComment, at uint64) (*Publication, error) {
	if !v.snapshot.Guests[w.ID] {
		return nil, colabstore.ErrDenied
	}
	all, blocks := v.Conversations(), object(v.Content["blocks"])
	seen := all.forGuest(blocks)
	record := func(kind, revision string, more Object) Object {
		out := Object{"version": json.Number("1"), "kind": kind, "spaceId": all.SpaceID, "pageId": all.PageID, "epoch": all.Epoch,
			"senderDevice": w.ID, "revision": revision, "deleted": false, "deviceName": name, "at": number(at)}
		for key, value := range more {
			out[key] = value
		}
		return out
	}
	var records []Record
	add := func(root, id string, value Object) {
		records = append(records, Record{Root: root, Key: id + ":" + str(value["revision"]), Value: value})
	}
	comment := func(id, revision string, thread Reference, sequence string) Object {
		return record("comment", revision, Object{"messageId": id, "sequence": sequence, "body": c.Body, "thread": Object{"writer": thread.Writer, "id": thread.Id}})
	}
	switch {
	case c.Message != "":
		if c.Thread != nil || c.Block != "" || c.Quote != nil || c.Delete != (c.Body == "") {
			return nil, ErrInvalid
		}
		thread, own := seen.own(w.ID, c.Message)
		if own == nil {
			return nil, ErrThreadNotFound
		}
		if own.Revision != c.Revision {
			return nil, colabstore.ErrConflict
		}
		next := comment(own.Id, number(integer(own.Revision)+1), Reference{thread.Writer, thread.Id}, own.Sequence)
		next["deleted"] = c.Delete
		add("messages", own.Id, next)
	case c.Body == "" || c.Delete || c.Revision != "":
		return nil, ErrInvalid
	case c.Thread != nil:
		if c.Block != "" || c.Quote != nil {
			return nil, ErrInvalid
		}
		i := slices.IndexFunc(seen.Threads, func(t Thread) bool { return t.Writer == c.Thread.Writer && t.Id == c.Thread.Id })
		if i < 0 {
			return nil, ErrThreadNotFound
		}
		last := uint64(0)
		for _, m := range seen.Threads[i].Comments {
			last = max(last, integer(m.Sequence))
		}
		add("messages", ids[1], comment(ids[1], "1", *c.Thread, number(last+1)))
	default:
		if !currentBlocks(blocks)(c.Block) {
			return nil, ErrThreadNotFound
		}
		at := Object{"block": c.Block}
		if c.Quote != nil {
			at["quote"] = Object{"exact": c.Quote.Exact, "prefix": c.Quote.Prefix, "suffix": c.Quote.Suffix}
		}
		add("threads", ids[0], record("thread", "1", Object{"threadId": ids[0], "anchor": at, "resolved": false}))
		add("messages", ids[1], comment(ids[1], "1", Reference{w.ID, ids[0]}, "1"))
	}
	for _, r := range records {
		if colabschema.ValidateOwnRecord(r.Root, r.Key, r.Value) != nil {
			return nil, ErrInvalid
		}
	}
	return o.PrepareOwn(ctx, v, w, op, records)
}

// GuestConversations are the page's comments as a guest gets them. What a guest
// reads, answers and changes is all looked up here.
type GuestConversations struct {
	Threads []Thread
	Replies []GuestReply
}

func (v *View) ForGuest() GuestConversations {
	return v.Conversations().forGuest(object(v.Content["blocks"]))
}

// forGuest keeps the threads on the page's current blocks: no Chat, no
// attachments, nothing that a deleted one said, not who was told, and a quote
// only while its words are in the block.
func (c Conversations) forGuest(blocks Object) GuestConversations {
	current := currentBlocks(blocks)
	threads := []Thread{}
	for _, t := range c.Threads {
		at, onBlock := t.Anchor.(BlockAnchor)
		if !onBlock || t.Deleted || !current(at.Block) {
			continue
		}
		if at.Quote != nil && !quoted(blocks, at.Block, current, *at.Quote) {
			at.Quote = nil
			t.Anchor = at
		}
		t.Status, t.Notifications = nil, nil
		comments := []Comment{}
		for _, m := range t.Comments {
			m.Attachments = nil
			if m.Deleted {
				m.Body = ""
			}
			comments = append(comments, m)
		}
		t.Comments = comments
		threads = append(threads, t)
	}
	return GuestConversations{threads, c.guestReplies(threads)}
}

// currentBlocks reports whether a block is on the page now: neither it nor one
// that it is in is deleted.
func currentBlocks(blocks Object) func(string) bool {
	hidden := colabschema.HiddenBlocks(blocks)
	return func(id string) bool {
		_, off := hidden[id]
		return object(blocks[id]) != nil && !off
	}
}

// quoted reports whether a block, or a row of a table, has the quoted words
// now, in anything that a guest gets of it. Spaces count as one, as the browser
// quotes them.
func quoted(blocks Object, id string, current func(string) bool, q Quote) bool {
	words := func(s string) string { return strings.Join(strings.Fields(s), " ") }
	want := words(q.Prefix + q.Exact + q.Suffix)
	var in func(any) bool
	in = func(value any) bool {
		switch v := value.(type) {
		case string:
			return strings.Contains(words(v), want)
		case []any:
			return slices.ContainsFunc(v, in)
		case map[string]any:
			for _, each := range v {
				if in(each) {
					return true
				}
			}
		}
		return false
	}
	has := func(id string) bool {
		b := object(blocks[id])
		return in(b["text"]) || in(b["cells"]) || in(b["props"])
	}
	if want == "" || has(id) {
		return want != ""
	}
	for row, b := range blocks {
		if m := object(b); m["type"] == "row" && m["parent"] == id && current(row) && has(row) {
			return true
		}
	}
	return false
}

func (g GuestConversations) own(writer, message string) (Thread, *Comment) {
	for _, t := range g.Threads {
		for i, m := range t.Comments {
			if m.Writer == writer && m.Id == message && !m.Deleted {
				return t, &t.Comments[i]
			}
		}
	}
	return Thread{}, nil
}

// GuestReply is what an agent answered in a thread. What it was asked and where
// it runs stays with the owner.
type GuestReply struct {
	Writer     string   `json:"writer"`
	Id         string   `json:"id"`
	Thread     string   `json:"thread"`
	MessageIDs []string `json:"messageIds"`
	AgentName  string   `json:"agentName"`
	At         string   `json:"at"`
	Body       string   `json:"body"`
}

// guestReplies are the agents' answers in the threads that a guest gets, to
// comments that are still there.
func (c Conversations) guestReplies(threads []Thread) []GuestReply {
	live := map[[2]string]bool{}
	for _, t := range threads {
		for _, m := range t.Comments {
			live[[2]string{t.Id, m.Id}] = !m.Deleted
		}
	}
	out := []GuestReply{}
	for _, a := range c.Asks {
		if a.Reply != nil && slices.ContainsFunc(a.MessageIDs, func(id string) bool { return live[[2]string{a.Thread, id}] }) {
			out = append(out, GuestReply{Writer: a.Writer, Id: a.OperationID, Thread: a.Thread, MessageIDs: a.MessageIDs, AgentName: a.AgentName, At: number(a.IssuedAt), Body: a.Reply.Body})
		}
	}
	return out
}

// GuestWriter is a member's writer, with the hub as its keeper.
func (o *Owner) GuestWriter(ctx context.Context, member string) (Writer, error) {
	id, seed, err := o.Store.GuestWriter(ctx, o.Key, member)
	return Writer{ID: id, Seed: seed}, err
}

// GuestWrote reports whether a guest's new comment is stored already, under the
// operation that is its ID.
func (v *View) GuestWrote(writer, operation string, c GuestComment) bool {
	if c.Message != "" {
		return false
	}
	_, own := v.ForGuest().own(writer, operation)
	return own != nil && own.Body == c.Body
}
