package serve

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"github.com/coder/websocket"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// An editor link's edit request, stored from its own stream, is saved by
// the owner once; a viewer link cannot store one, and a request on a moved
// base without hunks is a conflict.
func TestAnEditorLinksEditRequestIsAppliedOnceByTheOwner(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	f.create(t)
	f.manage(t, "page.share", object{"pageId": id(1), "mode": "link"})
	type link struct {
		chain  *colabmodel.CertificateChain
		writer page.Writer
	}
	add := func(n int, role string) link {
		var seed [32]byte
		seed[0] = byte(n)
		ack := f.manage(t, "link.add", object{"linkId": id(n), "role": role, "pages": []string{id(1)}, "seed": encode(seed[:])})
		head := ack["membershipHead"].(object)
		hash, _ := colabmodel.Binary(head["statementHash"].(string), 32)
		chain, err := colabmodel.LinkDeviceChain(seed, f.Space(), id(n), head["revision"].(string), [32]byte(hash), colabmodel.LinkDoor)
		must(t, err)
		device, sign, err := colabmodel.LinkDevice(seed, f.Space(), id(n), colabmodel.LinkDoor)
		must(t, err)
		return link{chain, page.Writer{ID: device, Seed: sign}}
	}
	editor, viewer := add(51, "editor"), add(52, "viewer")
	request := func(op, base, source string) object {
		sum := sha256.Sum256([]byte(source))
		return object{"version": 1, "kind": "edit-request", "operationId": op, "baseSha256": base, "sourceSha256": encode(sum[:]), "source": source}
	}
	// seal signs the request into the link's own stream.
	seal := func(l link, op string, value object) ([]*colabmodel.ObjectEnvelope, error) {
		v, err := f.owner.Read(t.Context(), id(1))
		must(t, err)
		pub, err := f.owner.PrepareOwn(t.Context(), v, l.writer, op, []page.Record{{Root: "intents", Key: op, Value: value}})
		if err != nil {
			return nil, err
		}
		raw, err := pub.LocalWrite()
		must(t, err)
		var w struct {
			SignedJob colabmodel.SignedJob `json:"signedJob"`
			Packet    string               `json:"packet"`
		}
		must(t, json.Unmarshal(raw, &w))
		packet, _ := colabmodel.Binary(w.Packet, 1<<22)
		public := ed25519.NewKeyFromSeed(l.writer.Seed[:]).Public().(ed25519.PublicKey)
		return w.SignedJob.Verify(packet, public)
	}
	// The editor's session socket, after its catch-up.
	chainJSON, err := editor.chain.JSON()
	must(t, err)
	granted := f.session(t, linkReader{chainJSON, ed25519.NewKeyFromSeed(editor.writer.Seed[:])}, 200)
	c := f.dialReader(t, granted["token"].(string))
	epoch := granted["epoch"].(string)
	send := func(kind string, fields object) {
		t.Helper()
		fields["version"], fields["space"], fields["page"], fields["epoch"], fields["type"] = 1, f.Space(), id(1), epoch, kind
		must(t, c.Write(t.Context(), websocket.MessageText, wire(t, fields)))
	}
	send("hello", object{"device": granted["principal"], "membershipRevision": "0", "cursors": []any{}})
	for range 15 {
		out := receive(t, c, "catchup")
		send("ack", object{"cursors": []any{}})
		if out["more"] == false {
			break
		}
	}
	next := func() object {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
		defer cancel()
		_, raw, err := c.Read(ctx)
		must(t, err)
		var fields object
		must(t, json.Unmarshal(raw, &fields))
		// Live frames, including receipts, consume the same credit as catch-up.
		send("ack", object{"cursors": []any{}})
		return fields
	}
	// store sends the request over the link session, as the browser does.
	store := func(l link, op string, value object) error {
		envelopes, err := seal(l, op, value)
		if err != nil {
			return err
		}
		for _, env := range envelopes {
			h, err := env.Header()
			must(t, err)
			hash, err := env.Hash()
			must(t, err)
			send("append", object{"streamId": l.writer.ID, "seq": h.Context.StreamSeq, "envelopeHash": encode(hash[:]), "envelope": encode(env.Bytes())})
			// The page's sockets, this one included, also get the append.
			got := next()
			for got["type"] == "broadcast" {
				got = next()
			}
			if got["type"] != "receipt" || got["seq"] != h.Context.StreamSeq {
				t.Fatal(got)
			}
		}
		return nil
	}
	html := func() string {
		v, err := f.owner.Read(t.Context(), id(1))
		must(t, err)
		return v.Content["html"].(string)
	}
	sc := scope{f.Space(), id(1), "1"}
	snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, id(1))
	must(t, err)
	sc.Epoch = number(snap.Authority.Policy.Epoch)
	if _, err := seal(viewer, id(60), request(id(60), digest([]byte("first")), "<p>viewer</p>")); err == nil {
		t.Fatal("a viewer link stored an edit request")
	}
	must(t, store(editor, id(61), request(id(61), digest([]byte("first")), "<p>Edited through a link</p>")))
	// The serve settles it after the append, on its own.
	for i := 0; html() != "<p>Edited through a link</p>"; i++ {
		if i == 50 {
			t.Fatal("the edit request was not applied", html())
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Settled once: a second pass changes nothing.
	f.applyEditRequests(t.Context(), sc)
	decided, err := f.owner.Store.EditDecisions(t.Context(), id(1), snap.Authority.Policy.Epoch)
	must(t, err)
	if !decided[[2]string{editor.writer.ID, id(61)}] {
		t.Fatal(decided)
	}
	// Metadata requests: the owner answers each with a published result
	// bound to the exact request. A stale target is refused as stale; an
	// identity Core cannot verify (no Core here) is refused as unverified.
	result := func(op string) object {
		t.Helper()
		for i := 0; ; i++ {
			v, err := f.owner.Read(t.Context(), id(1))
			must(t, err)
			messages, _ := v.Own[f.local.ID]["messages"].(object)
			if r, ok := messages[editor.writer.ID+":"+op+":edit-result"].(object); ok {
				return r
			}
			if i == 50 {
				t.Fatal("no edit result for", op)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	creator := func(op string, target object) object {
		return object{"version": 2, "kind": "edit-request", "operationId": op, "action": "creator.set", "body": object{"selector": "reviewer"}, "target": target}
	}
	stale := creator(id(63), object{"creator": object{"agent": object{"id": id(9), "name": "someone"}}, "creationRecipient": nil})
	must(t, store(editor, id(63), stale))
	got := result(id(63))
	if r := got["result"].(object); r["state"] != "rejected" || r["code"] != "COLAB_STALE_BASE" {
		t.Fatal(got)
	}
	canonical, err := canonicalJSON(stale)
	must(t, err)
	if sum := sha256.Sum256(canonical); got["requestSha256"] != encode(sum[:]) || got["writer"] != editor.writer.ID {
		t.Fatal(got)
	}
	must(t, store(editor, id(64), creator(id(64), object{"creator": nil, "creationRecipient": nil})))
	if r := result(id(64))["result"].(object); r["code"] != "COLAB_IDENTITY_UNVERIFIED" {
		t.Fatal(r)
	}
	// A request made on the old base, without hunks, conflicts.
	must(t, store(editor, id(62), request(id(62), digest([]byte("first")), "<p>late</p>")))
	f.applyEditRequests(t.Context(), sc)
	if got := html(); got != "<p>Edited through a link</p>" {
		t.Fatal("a stale request was applied", got)
	}
}
