package serve

import (
	"github.com/coder/websocket"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// A browser that combines its own stream stores a checkpoint; every page
// socket hears its notice, as Rust's announce_checkpoint sends it.
func TestABrowsersStoredCheckpointIsAnnouncedToEveryPageSocket(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	f.register(t, 5)
	a, b := f.dial(t, 4), f.dial(t, 5)
	f.hello(t, a, 4)
	f.hello(t, b, 5)
	snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, id(1))
	must(t, err)
	base := colabmodel.ObjectContext{Space: f.Space(), Page: id(1), Epoch: "1", Kind: "update", Namespace: "content", AuthorDevice: id(4), MembershipRevision: "2", StreamSeq: "1"}
	update, err := colabmodel.SealObject(base, snap.Secret, [32]byte{4}, []byte("opaque update"))
	must(t, err)
	hash, err := update.Hash()
	must(t, err)
	f.send(t, a, "append", object{"streamId": id(4), "seq": "1", "envelopeHash": encode(hash[:]), "envelope": encode(update.Bytes())})
	receive(t, a, "receipt")
	receive(t, a, "broadcast")
	receive(t, b, "broadcast")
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
		if got["streamId"] != id(4) || got["namespace"] != "content" || got["seq"] != "1" || got["envelopeHash"] != encode(cpHash[:]) {
			t.Fatal(got)
		}
	}
}
