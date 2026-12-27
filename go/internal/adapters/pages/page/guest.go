package page

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

// PrepareGuestComment makes a guest's comment, signed by their writer w. ids
// are the new thread's and the new comment's.
func (o *Owner) PrepareGuestComment(ctx context.Context, v *View, w Writer, name, op string, ids [2]string, c GuestComment, at uint64) (*Publication, error) {
	if !v.snapshot.Guests[w.ID] {
		return nil, spacestore.ErrDenied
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
	live := func(id string) bool {
		block := object(object(v.Content["blocks"])[id])
		return block != nil && block["deleted"] == nil
	}
	to, err := c.Place(all.Threads, live, w.ID, ids)
	if errors.Is(err, pagerecord.ErrStale) {
		err = spacestore.ErrConflict
	}
	if err != nil {
		return nil, err
	}
	var records []Record
	add := func(root, id string, value Object) {
		records = append(records, Record{Root: root, Key: id + ":" + str(value["revision"]), Value: value})
	}
	if to.Opens != nil {
		at := Object{"block": to.Opens.Block}
		if q := to.Opens.Quote; q != nil {
			at["quote"] = Object{"exact": q.Exact, "prefix": q.Prefix, "suffix": q.Suffix}
		}
		add("threads", to.Thread.Id, record("thread", "1", Object{"threadId": to.Thread.Id, "anchor": at, "resolved": false}))
	}
	add("messages", to.ID, record("comment", number(to.Revision), Object{"messageId": to.ID, "sequence": number(to.Sequence), "deleted": to.Deleted, "body": to.Body,
		"thread": Object{"writer": to.Thread.Writer, "id": to.Thread.Id}}))
	for _, r := range records {
		if pageschema.ValidateOwnRecord(r.Root, r.Key, r.Value) != nil {
			return nil, ErrInvalid
		}
	}
	return o.PrepareOwn(ctx, v, w, op, records)
}

// GuestThreads are the page's comments as a guest gets them.
func (c Conversations) GuestThreads() []Thread { return pagerecord.GuestThreads(c.Threads) }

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
			live[[2]string{t.Id, m.Id}] = t.ForGuests() && !m.Deleted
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

// GuestWrote reports whether a guest's new comment is stored already, under the
// operation that is its ID.
func (v *View) GuestWrote(writer, operation string, c GuestComment) bool {
	if c.Message != "" {
		return false
	}
	_, own := pagerecord.GuestOwn(v.Conversations().Threads, writer, operation)
	return own != nil && own.Body == c.Body
}
