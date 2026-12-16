package serve

import (
	"github.com/coder/websocket"
	"os"
	"testing"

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
