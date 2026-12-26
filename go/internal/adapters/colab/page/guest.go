package page

import (
	"context"
	"encoding/json"
	"maps"
	"slices"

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
	all := v.Conversations()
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
		thread, own := all.guestOwn(w.ID, c.Message)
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
		i := slices.IndexFunc(all.Threads, func(t Thread) bool { return t.Writer == c.Thread.Writer && t.Id == c.Thread.Id })
		if i < 0 || !all.Threads[i].forGuests() {
			return nil, ErrThreadNotFound
		}
		last := uint64(0)
		for _, m := range all.Threads[i].Comments {
			last = max(last, integer(m.Sequence))
		}
		add("messages", ids[1], comment(ids[1], "1", *c.Thread, number(last+1)))
	default:
		block := object(object(v.Content["blocks"])[c.Block])
		if block == nil || block["deleted"] != nil {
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

// forGuests reports whether a guest sees a thread: those on the page's blocks,
// never Chat, the page's or a topic's.
func (t Thread) forGuests() bool {
	at, onBlock := t.Anchor.(BlockAnchor)
	return onBlock && !t.Deleted && t.Id != colabschema.TopicChatID(t.Writer, at.Block)
}

func (c Conversations) guestOwn(writer, message string) (Thread, *Comment) {
	for _, t := range c.Threads {
		if !t.forGuests() {
			continue
		}
		for i, m := range t.Comments {
			if m.Writer == writer && m.Id == message && !m.Deleted {
				return t, &t.Comments[i]
			}
		}
	}
	return Thread{}, nil
}

// GuestThreads are the page's comments as a guest gets them: no Chat, no
// attachments, nothing that a deleted one said, and not who was told.
func (c Conversations) GuestThreads() []Thread {
	out := []Thread{}
	for _, t := range c.Threads {
		if !t.forGuests() {
			continue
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
		out = append(out, t)
	}
	return out
}

// About are the conversations on these blocks, as an archived topic keeps them
// (#9479): a record that is only shown. What a deleted comment said is not in it.
func (c Conversations) About(blocks map[string]bool) Conversations {
	threads, asks := c.Threads, c.Asks
	c.Threads, c.Asks = []Thread{}, []Ask{}
	kept := map[string]bool{}
	for _, t := range threads {
		if at, onBlock := t.Anchor.(BlockAnchor); !onBlock || !blocks[at.Block] || t.Deleted {
			continue
		}
		comments := slices.Clone(t.Comments)
		for i := range comments {
			if comments[i].Deleted {
				comments[i].Body, comments[i].Attachments = "", nil
			}
		}
		t.Comments, kept[t.Id] = comments, true
		c.Threads = append(c.Threads, t)
	}
	for _, a := range asks {
		if kept[a.Thread] {
			c.Asks = append(c.Asks, a)
		}
	}
	return c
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

// GuestReplies are the agents' answers in the threads that a guest gets, to
// comments that are still there.
func (c Conversations) GuestReplies() []GuestReply {
	live := map[[2]string]bool{}
	for _, t := range c.Threads {
		for _, m := range t.Comments {
			live[[2]string{t.Id, m.Id}] = t.forGuests() && !m.Deleted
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

// GuestWriterID is the ID of a member's writer, which it does not make.
func (o *Owner) GuestWriterID(member string) (string, error) { return o.Key.GuestWriterID(member) }

// crowded is half of the changes that a page can hold since its checkpoints.
const crowded = 100

// CombineGuests makes room on a crowded page: it combines the changes of its
// guests and of this writer. It returns the page as it is then.
func (o *Owner) CombineGuests(ctx context.Context, v *View, w Writer) (*View, error) {
	if u := v.tally(""); u.Updates < crowded && u.TailBytes < u.TailBytesLimit/2 {
		return v, nil
	}
	for _, id := range slices.Sorted(maps.Keys(v.streams)) {
		if id != w.ID && !v.snapshot.Guests[id] || v.snapshot.Revoked[id] {
			continue
		}
		n, err := o.Compact(ctx, v, w, id)
		if err != nil {
			return nil, err
		}
		if n > 0 {
			if v, err = o.Read(ctx, v.snapshot.Authority.Page); err != nil {
				return nil, err
			}
		}
	}
	return v, nil
}

// GuestWrote reports whether a guest's new comment is stored already, under the
// operation that is its ID.
func (v *View) GuestWrote(writer, operation string, c GuestComment) bool {
	if c.Message != "" {
		return false
	}
	_, own := v.Conversations().guestOwn(writer, operation)
	return own != nil && own.Body == c.Body
}
