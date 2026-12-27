package serve

import (
	"os"
	"testing"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// A browser that combines its own stream stores a checkpoint; every page
// socket hears its notice, as Rust's announce_checkpoint sends it.
func TestABrowsersStoredCheckpointIsAnnouncedToEveryPageSocket(t *testing.T) {
	for _, namespace := range []string{"own", "content"} {
		t.Run(namespace, func(t *testing.T) { checkStoredCheckpoint(t, namespace) })
	}
}
func checkStoredCheckpoint(t *testing.T, namespace string) {
	f := start(t)
	f.create(t)
	f.register(t, 5)
	b := f.dial(t, 5)
	f.hello(t, b, 5)
	// The live reader has never seen the new writer's certificate.
	f.register(t, 4)
	a := f.dial(t, 4)
	f.hello(t, a, 4)
	snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, id(1))
	must(t, err)
	base := colabmodel.ObjectContext{Space: f.Space(), Page: id(1), Epoch: "1", Kind: "update", Namespace: namespace, AuthorDevice: id(4), MembershipRevision: "2", StreamSeq: "1"}
	update, err := colabmodel.SealObject(base, snap.Secret, [32]byte{4}, []byte("opaque update"))
	must(t, err)
	hash, err := update.Hash()
	must(t, err)
	f.send(t, a, "append", object{"streamId": id(4), "seq": "1", "envelopeHash": encode(hash[:]), "envelope": encode(update.Bytes())})
	receive(t, a, "receipt")
	receive(t, a, "broadcast")
	broadcast := receive(t, b, "broadcast")
	chains, _ := broadcast["chains"].([]any)
	raw, err := snap.Devices[id(4)].JSON()
	must(t, err)
	if len(chains) != 1 || chains[0].(object)["deviceId"] != id(4) || chains[0].(object)["chain"] != encode(raw) {
		t.Fatal("missing live writer proof")
	}
	covering := base
	covering.Kind, covering.PrevHash = "checkpoint", hash
	checkpoint, err := colabmodel.SealObject(covering, snap.Secret, [32]byte{4}, []byte("opaque checkpoint"))
	must(t, err)
	cpHash, err := checkpoint.Hash()
	must(t, err)
	f.send(t, a, "append", object{"streamId": id(4), "seq": "1", "envelopeHash": encode(cpHash[:]), "envelope": encode(checkpoint.Bytes())})
	receive(t, a, "receipt")
	for _, tab := range []*websocket.Conn{a, b} {
		got := receive(t, tab, "checkpoint")
		if got["streamId"] != id(4) || got["namespace"] != namespace || got["seq"] != "1" || got["envelopeHash"] != encode(cpHash[:]) {
			t.Fatal(got)
		}
	}
}

// A combine of the serve's own stream from the CLI reaches an open page.
func TestACLICompactionAnnouncesTheServesCheckpoints(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 2)
	conn := f.dial(t, 2)
	f.hello(t, conn, 2)
	exe, err := os.Executable()
	must(t, err)
	r, err := Compact(t.Context(), f.root, exe, id(1))
	must(t, err)
	if r["compacted"] != true {
		t.Fatal(r)
	}
	got := receive(t, conn, "checkpoint")
	if got["streamId"] != f.local.ID || got["seq"] == nil {
		t.Fatal(got)
	}
}

// A browser requests a page combine, which folds another device's stream
// under the owner's key. The reader and requester must see both cuts before
// the compact reply, so neither relies on a stale page revision.
func TestPageCombineNotifiesSubscribersBeforeReply(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	f.register(t, 5)
	ctx := t.Context()
	v, err := f.owner.Read(ctx, id(1))
	must(t, err)
	writer := page.Writer{ID: id(4), Seed: [32]byte{4}}
	op := id(70)
	msg := object{"version": 1, "kind": "edit-request", "operationId": op, "baseSha256": digest([]byte("first")), "sourceSha256": digest([]byte("new")), "source": "new"}
	pub, err := f.owner.PrepareOwn(ctx, v, writer, op, []page.Record{{Root: "intents", Key: op, Value: msg}})
	must(t, err)
	_, accepted, err := f.owner.Commit(ctx, pub)
	must(t, err)
	if accepted != colabstore.New {
		t.Fatal("missing writer update")
	}
	a, b := f.dial(t, 4), f.dial(t, 5)
	f.hello(t, a, 4)
	f.hello(t, b, 5)
	f.send(t, a, "compact", object{})
	for _, tab := range []*websocket.Conn{a, b} {
		for _, stream := range []string{f.local.ID, writer.ID} {
			for _, ns := range []colabstore.Namespace{colabstore.Content, colabstore.Own} {
				got := receive(t, tab, "checkpoint")
				snap, err := f.owner.Store.Snapshot(ctx, f.owner.Key, id(1))
				must(t, err)
				cp, ok := snap.Streams[stream].Checkpoints[ns]
				if !ok || got["streamId"] != stream || got["namespace"] != string(ns) || got["seq"] != number(cp.Sequence) || got["envelopeHash"] != encode(cp.Hash[:]) {
					t.Fatal("notice disagrees with stored checkpoint", got)
				}
				f.send(t, tab, "ack", object{"cursors": []any{}})
			}
		}
	}
	if got := receive(t, a, "compactresult"); got["report"].(object)["compacted"] != true {
		t.Fatal(got)
	}
	f.send(t, a, "compact", object{})
	if got := receive(t, a, "compactresult"); got["report"].(object)["compacted"] != false {
		t.Fatal(got)
	}
}

// A tab that was away while its page was combined names the single updates it
// holds. The serve never takes them in silence, or the tab's page revision
// would stay old: it asks for a full catch-up, or sends the checkpoint.
func TestAReturningTabLearnsThatItsPageWasCombined(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	f.register(t, 5)
	ctx := t.Context()
	v, err := f.owner.Read(ctx, id(1))
	must(t, err)
	writer := page.Writer{ID: id(4), Seed: [32]byte{4}}
	op := id(70)
	msg := object{"version": 1, "kind": "edit-request", "operationId": op, "baseSha256": digest([]byte("first")), "sourceSha256": digest([]byte("new")), "source": "new"}
	pub, err := f.owner.PrepareOwn(ctx, v, writer, op, []page.Record{{Root: "intents", Key: op, Value: msg}})
	must(t, err)
	_, _, err = f.owner.Commit(ctx, pub)
	must(t, err)
	snap, err := f.owner.Store.Snapshot(ctx, f.owner.Key, id(1))
	must(t, err)
	last := func(stream string) object {
		updates := snap.Streams[stream].Updates
		e := updates[len(updates)-1]
		return object{"streamId": stream, "namespace": string(e.Namespace), "seq": number(e.Sequence), "envelopeHash": encode(e.Hash[:])}
	}
	serves, folded := last(f.local.ID), last(writer.ID)
	a := f.dial(t, 4)
	f.hello(t, a, 4)
	f.send(t, a, "compact", object{})
	for range 4 {
		receive(t, a, "checkpoint")
		f.send(t, a, "ack", object{"cursors": []any{}})
	}
	receive(t, a, "compactresult")
	back := func(cursors ...any) *websocket.Conn {
		c := f.dial(t, 5)
		f.send(t, c, "hello", object{"device": id(5), "membershipRevision": "0", "cursors": cursors})
		return c
	}
	for _, cursors := range [][]any{{serves}, {serves, folded}} {
		if got := receive(t, back(cursors...), "error"); got["code"] != "RESYNC_REQUIRED" {
			t.Fatal(got)
		}
	}
	// A fold keeps the update at its cut, so this position still holds. The
	// checkpoint of the other namespace then says that the stream was combined.
	c, told := back(folded), false
	for more := true; more; {
		out := receive(t, c, "catchup")
		for _, stream := range out["streams"].([]any) {
			if s := stream.(object); s["streamId"] == writer.ID && s["checkpoint"] != nil {
				told = true
			}
		}
		more = out["more"] == true
		f.send(t, c, "ack", object{"cursors": []any{}})
	}
	if !told {
		t.Fatal("a combined stream looked unchanged")
	}
}
