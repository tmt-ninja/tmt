package serve

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

var otherDevice = page.Writer{ID: id(4), Seed: [32]byte{4}}

func (f *fixture) commentRecord(t *testing.T, w page.Writer, n int) page.Record {
	t.Helper()
	var value object
	must(t, json.Unmarshal(wire(t, object{"version": 1, "kind": "comment", "spaceId": f.Space(), "pageId": id(1), "epoch": "1", "senderDevice": w.ID, "revision": "1", "deleted": false, "deviceName": "Laptop", "at": "2", "messageId": id(n), "thread": object{"writer": w.ID, "id": w.ID}, "body": fmt.Sprint("comment ", n)}), &value))
	return page.Record{Root: "messages", Key: id(n) + ":1", Value: value}
}

// prepareComment signs one comment of a device, as its tab does.
func (f *fixture) prepareComment(t *testing.T, w page.Writer, n int) *page.Publication {
	t.Helper()
	p, err := f.owner.PrepareOwn(t.Context(), f.read(t, id(1)), w, colabmodel.NewGeneratedID(), []page.Record{f.commentRecord(t, w, n)})
	must(t, err)
	return p
}

// smallUpdate signs a change that adds nothing, which counts like any other
// and needs no decoder.
func (f *fixture) smallUpdate(t *testing.T, w page.Writer) colabstore.Envelope {
	t.Helper()
	return smallUpdates(t, f.snapshot(t), f.Space(), id(1), w, 1)[0]
}

// smallUpdates signs the next n such changes of one writer.
func smallUpdates(t *testing.T, snap *colabstore.PageSnapshot, space, page string, w page.Writer, n int) (out []colabstore.Envelope) {
	t.Helper()
	next := colabstore.Envelope{Stream: colabstore.Stream{Page: page, ID: w.ID, Epoch: 1}, Namespace: colabstore.Own, Sequence: 1}
	if st := snap.Streams[w.ID]; st != nil {
		next.Sequence, next.Previous = st.Last+1, st.Hash
	}
	for range n {
		c := colabmodel.ObjectContext{Space: space, Page: page, Epoch: "1", Kind: "update", Namespace: "own", AuthorDevice: w.ID, MembershipRevision: number(snap.Authority.Head.Revision), StreamSeq: "1"}
		if next.Sequence > 1 {
			c.StreamSeq, c.PrevHash = number(next.Sequence), next.Previous
		}
		obj, err := colabmodel.SealObject(c, snap.Secret, w.Seed, []byte{0, 0})
		must(t, err)
		next.Hash, err = obj.Hash()
		must(t, err)
		next.Bytes = obj.Bytes()
		out = append(out, next)
		next.Sequence, next.Previous = next.Sequence+1, next.Hash
	}
	return out
}

func (f *fixture) usage(t *testing.T) page.Usage {
	t.Helper()
	u, err := f.read(t, id(1)).Usage(f.local.ID)
	must(t, err)
	return u
}

// agentWrites is what an agent's commands do to a page, each through the
// running serve as another process does it.
func (f *fixture) agentWrites(t *testing.T) {
	t.Helper()
	publish := func(name string, prepare func(*page.Owner, *page.View, page.Writer) (*page.Publication, error)) {
		t.Helper()
		out, err := Publish(t.Context(), f.root, f.exe, id(1), prepare)
		if err != nil || out.Status != "committed" {
			t.Fatal(name, out, err)
		}
	}
	publish("lock", func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
		records, err := v.LockRecords(w.ID, nil, object{"id": id(70), "name": "agent"}, object{"whole": true}, id(71))
		if err != nil {
			return nil, err
		}
		return o.PrepareOwn(t.Context(), v, w, colabmodel.NewGeneratedID(), records)
	})
	publish("edit", func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
		return o.PrepareContent(t.Context(), v, w, colabmodel.NewGeneratedID(), colabdecoder.ContentEdit{Source: "by the agent"})
	})
}

// A person's tab writes as another device of the owner. However much it
// writes, the page stays below its limit and open for agents (#8976).
func TestAPageThatAnotherDeviceWritesStaysBelowItsLimit(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	c := f.dial(t, 4)
	c.SetReadLimit(-1)
	f.hello(t, c, 4)
	// Every fifth change is a comment.
	const changes, comments = 300, 60
	for i := range changes {
		updates := []colabstore.Envelope{f.smallUpdate(t, otherDevice)}
		if i%5 == 0 {
			var err error
			updates, _, err = f.prepareComment(t, otherDevice, 1000+i).Updates()
			must(t, err)
		}
		for _, u := range updates {
			hash := encode(u.Hash[:])
			f.send(t, c, "append", object{"streamId": id(4), "seq": number(u.Sequence), "envelopeHash": hash, "envelope": encode(u.Bytes)})
			if got := f.await(t, c, "receipt"); got["envelopeHash"] != hash {
				t.Fatal("receipt for another update", got)
			}
		}
	}
	// The last append's combine runs after its receipt, under the writer lock.
	f.writer.Lock()
	f.writer.Unlock()
	if u := f.usage(t); u.Updates >= 100 {
		t.Fatalf("%d of %d changes wait on the page", u.Updates, u.UpdateLimit)
	}
	if got := len(f.read(t, id(1)).Own[id(4)]["messages"].(object)); got != comments {
		t.Fatal("comments", got)
	}
	f.agentWrites(t)
}

// await reads past what the serve tells every tab until its answer comes.
func (f *fixture) await(t *testing.T, c *websocket.Conn, kind string) object {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), receiveWait)
	defer cancel()
	for {
		_, raw, err := c.Read(ctx)
		must(t, err)
		var got object
		must(t, json.Unmarshal(raw, &got))
		f.send(t, c, "ack", object{"cursors": []any{}})
		switch got["type"] {
		case kind:
			return got
		case "checkpoint", "broadcast":
		default:
			t.Fatalf("wanted %s, got %.300s", kind, raw)
		}
	}
}

const filledComments = 5

// fill writes updates of the other device past the serve, until the page
// holds as many as it can: a page from before it combined them.
func (f *fixture) fill(t *testing.T) {
	t.Helper()
	for i := range filledComments {
		_, _, err := f.owner.Commit(t.Context(), f.prepareComment(t, otherDevice, 2000+i))
		must(t, err)
	}
	for range 200 - f.usage(t).Updates {
		_, _, err := f.owner.Store.AppendDevice(t.Context(), f.owner.Key, f.context(t, 4), f.smallUpdate(t, otherDevice), false)
		must(t, err)
	}
	if u := f.usage(t); u.Updates != u.UpdateLimit || u.OtherDeviceUpdates < 190 {
		t.Fatal(u)
	}
}

// Every kind of write makes room on a full page once and goes on.
func TestAWriteToAFullPageMakesRoomAndGoesOn(t *testing.T) {
	html := func(t *testing.T) *fixture {
		f := start(t)
		f.create(t)
		f.register(t, 4)
		return f
	}
	// Each of these is a write from its own place in the code.
	for name, c := range map[string]struct {
		page  func(*testing.T) *fixture
		write func(*testing.T, *fixture)
	}{
		"a lock and an edit of an agent": {html, func(t *testing.T, f *fixture) { f.agentWrites(t) }},
		"a comment of an agent": {html, func(t *testing.T, f *fixture) {
			out, err := Publish(t.Context(), f.root, f.exe, id(1), func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
				return o.PrepareOwn(t.Context(), v, w, id(92), []page.Record{f.commentRecord(t, w, 93)})
			})
			if err != nil || out.Status != "committed" {
				t.Fatal(out, err)
			}
		}},
		"a subpage": {typedFixture, func(t *testing.T, f *fixture) {
			must(t, nativePage{f.Server}.commit(t.Context(), id(1), func(v *page.View) (*page.Publication, error) {
				edit := colabdecoder.ContentEdit{Structured: object{"kind": "work", "action": "subpage.attach", "body": object{"pageId": id(94)}}}
				attribute(edit.Structured, f.local.ID)
				return f.owner.PrepareContent(t.Context(), v, f.local, id(95), edit)
			}))
			if !strings.Contains(string(wire(t, f.read(t, id(1)).Content)), id(94)) {
				t.Fatal("no subpage")
			}
		}},
		"typing in the browser": {typedFixture, func(t *testing.T, f *fixture) {
			tab := f.openTab(t, f.dial(t, 4), id(4))
			tab.c.SetReadLimit(-1)
			tab.join(colabmodel.NewGeneratedID(), true)
			tab.send(typing("Typed. "))
			tab.changed()
			must(t, f.owner.WriteBack(t.Context(), id(1)))
			if !strings.Contains(string(wire(t, f.read(t, id(1)).Content)), "Typed. Start.") {
				t.Fatal("not written back")
			}
		}},
		"a title in the browser": {html, func(t *testing.T, f *fixture) {
			c := f.dial(t, 4)
			c.SetReadLimit(-1)
			f.send(t, c, "metadata", object{"operationId": id(91), "action": "page.title", "body": object{"title": "Renamed"}, "expectedRevision": f.read(t, id(1)).Revision})
			if got := f.await(t, c, "metadataresult"); got["state"] != "committed" {
				t.Fatal(got)
			}
			if got := f.read(t, id(1)).Content["meta"].(object)["title"]; got != "Renamed" {
				t.Fatal(got)
			}
		}},
		"a save in the browser": {html, func(t *testing.T, f *fixture) {
			c := f.dial(t, 4)
			c.SetReadLimit(-1)
			f.saveText(t, c, 90, "first", "saved")
			if got := f.await(t, c, "saveresult"); got["state"] != "committed" {
				t.Fatal(got)
			}
			if got := f.read(t, id(1)).Content["html"]; got != "saved" {
				t.Fatal(got)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			f := c.page(t)
			f.fill(t)
			c.write(t, f)
			if u := f.usage(t); u.Updates > 100 {
				t.Fatal("no room was made", u)
			}
			if got := len(f.read(t, id(1)).Own[id(4)]["messages"].(object)); got != filledComments {
				t.Fatal("comments lost", got)
			}
		})
	}
	t.Run("a command with no serve running", func(t *testing.T) {
		f := html(t)
		f.fill(t)
		f.halt(t)
		f.agentWrites(t)
	})
}

// The visit to a page at rest combines every owner device's updates too.
func TestAnIdlePageIsCombinedForEveryOwnerDevice(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	for range 60 {
		_, _, err := f.owner.Store.AppendDevice(t.Context(), f.owner.Key, f.context(t, 4), f.smallUpdate(t, otherDevice), false)
		must(t, err)
	}
	f.cleanIdle(t.Context(), id(1), time.Now(), idleLocked)
	if u := f.usage(t); u.Updates != 0 {
		t.Fatal("not combined", u)
	}
}

// Every open tab waits for the hub, so combining takes it only to store what
// it has prepared: here nothing can be decoded or merged while it is held
// (#8993).
func TestCombiningPreparesWithoutTheHub(t *testing.T) {
	for name, write := range map[string]func(*testing.T, *fixture, *websocket.Conn){
		"a change of another device": func(t *testing.T, f *fixture, c *websocket.Conn) {
			u := f.smallUpdate(t, otherDevice)
			f.send(t, c, "append", object{"streamId": id(4), "seq": number(u.Sequence), "envelopeHash": encode(u.Hash[:]), "envelope": encode(u.Bytes)})
			f.await(t, c, "receipt")
		},
		"an edit in the browser": func(t *testing.T, f *fixture, c *websocket.Conn) {
			f.send(t, c, "metadata", object{"operationId": id(91), "action": "page.title", "body": object{"title": "Renamed"}, "expectedRevision": f.read(t, id(1)).Revision})
			if got := f.await(t, c, "metadataresult"); got["state"] != "committed" {
				t.Fatal(got)
			}
		},
		"an agent's write": func(t *testing.T, f *fixture, _ *websocket.Conn) { f.agentWrites(t) },
	} {
		t.Run(name, func(t *testing.T) {
			f := start(t)
			f.create(t)
			f.register(t, 4)
			c := f.dial(t, 4)
			c.SetReadLimit(-1)
			f.hello(t, c, 4)
			for range 60 {
				_, _, err := f.owner.Store.AppendDevice(t.Context(), f.owner.Key, f.context(t, 4), f.smallUpdate(t, otherDevice), false)
				must(t, err)
			}
			f.read(t, id(1))
			f.decodesOnlyWithoutTheHub(t)
			write(t, f, c)
			f.writer.Lock() // the combine runs after the answer
			f.writer.Unlock()
			if u := f.usage(t); u.Updates > 10 {
				t.Fatal("not combined", u)
			}
		})
	}
}

// decodesOnlyWithoutTheHub fails every decode of a goroutine that holds both the
// write lock and the hub.
func (f *fixture) decodesOnlyWithoutTheHub(t *testing.T) {
	t.Helper()
	taken := func(r lockRank, held []lockRank) {
		if r == broadcastRank && slices.Contains(held, writeRank) {
			_ = f.owner.Decoder.SetDeadline(time.Nanosecond)
		}
	}
	released := func(r lockRank, _ string) {
		if r == broadcastRank {
			_ = f.owner.Decoder.SetDeadline(colabdecoder.Deadline)
		}
	}
	lockTaken.Store(&taken)
	lockReleased.Store(&released)
	t.Cleanup(func() { lockTaken.Store(nil); lockReleased.Store(nil) })
}
