package serve

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func (f *fixture) manage(t testing.TB, operation string, payload object) object {
	t.Helper()
	return f.managePage(t, id(1), operation, payload)
}
func (f *fixture) managePage(t testing.TB, pageID, operation string, payload object) object {
	t.Helper()
	c, err := f.Catalog(t.Context())
	must(t, err)
	body := wire(t, Management{Space: f.Space(), Page: pageID, Revision: c.Revision, ID: newTestID(t), Operation: operation, Payload: encode(wire(t, payload))})
	code, raw, err := Post(t.Context(), f.root, ManagementPath, body)
	must(t, err)
	if code != 200 {
		t.Fatalf("%s %d %s", operation, code, raw)
	}
	var out object
	must(t, json.Unmarshal(raw, &out))
	return out
}

var testIDs atomic.Int64

func newTestID(t testing.TB) string { return id(100 + int(testIDs.Add(1))) }

type linkReader struct {
	chain []byte
	sign  ed25519.PrivateKey
}

func (f *fixture) addLink(t *testing.T, link string, seed [32]byte) linkReader {
	t.Helper()
	return f.addPagesLink(t, link, seed, []string{id(1)})
}
func (f *fixture) addPagesLink(t *testing.T, link string, seed [32]byte, pages []string) linkReader {
	t.Helper()
	ack := f.manage(t, "link.add", object{"linkId": link, "role": "viewer", "pages": pages, "seed": encode(seed[:])})
	head := ack["membershipHead"].(object)
	hash, ok := colabmodel.Binary(head["statementHash"].(string), 32)
	if !ok {
		t.Fatal(ack)
	}
	chain, err := colabmodel.LinkDeviceChain(seed, f.Space(), link, head["revision"].(string), [32]byte(hash), colabmodel.LinkDoor)
	must(t, err)
	raw, err := chain.JSON()
	must(t, err)
	_, signSeed, err := colabmodel.LinkDevice(seed, f.Space(), link, colabmodel.LinkDoor)
	must(t, err)
	return linkReader{raw, ed25519.NewKeyFromSeed(signSeed[:])}
}

// session runs the challenge and signed exchange; a nil key signs wrongly.
func (f *fixture) session(t *testing.T, r linkReader, want int) object {
	t.Helper()
	raw := f.request(t, "POST", readerChallengePath, wire(t, object{"kind": "link", "space": f.Space(), "page": id(1), "chain": encode(r.chain)}), nil, want)
	if want != 200 {
		return nil
	}
	var c object
	must(t, json.Unmarshal(raw, &c))
	nonce, _ := colabmodel.Binary(c["nonce"].(string), 32)
	digest, _ := colabmodel.Binary(c["chainDigest"].(string), 32)
	input, err := colabmodel.ReaderSessionInput(c["challengeId"].(string), [32]byte(nonce), f.Space(), id(1), c["epoch"].(string), [32]byte(digest), uint64(c["expiresAt"].(float64)))
	must(t, err)
	if r.sign == nil {
		input = append(input, 0)
		r.sign = ed25519.NewKeyFromSeed(make([]byte, 32))
	}
	exchange := wire(t, object{"kind": "link", "challengeId": c["challengeId"], "signature": encode(ed25519.Sign(r.sign, input))})
	status := 200
	if r.sign.Equal(ed25519.NewKeyFromSeed(make([]byte, 32))) {
		status = 403
	}
	raw = f.request(t, "POST", readerSessionPath, exchange, nil, status)
	if status != 200 {
		// A failed proof consumed the challenge.
		f.request(t, "POST", readerSessionPath, exchange, nil, 403)
		return nil
	}
	var granted object
	must(t, json.Unmarshal(raw, &granted))
	return granted
}

func (f *fixture) dialReader(t *testing.T, token string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws://localhost/sync", &websocket.DialOptions{HTTPClient: f.client, Subprotocols: []string{protocol, readerProtocol + token}})
	must(t, err)
	t.Cleanup(func() { conn.CloseNow() })
	return conn
}

func TestLinkReaderSessionReadsOnlyWhileTheLinkLives(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	f.create(t)
	var seed [32]byte
	seed[0] = 5
	link := id(50)
	r := f.addLink(t, link, seed)
	// A private page admits no link reader, however valid the link.
	f.session(t, r, 403)
	f.manage(t, "page.share", object{"pageId": id(1), "mode": "link"})
	f.session(t, linkReader{r.chain, nil}, 200)
	granted := f.session(t, r, 200)
	if granted["principal"] == nil || granted["page"] != id(1) {
		t.Fatal(granted)
	}
	// No owner context and no ticket: denied.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, _, err := websocket.Dial(ctx, "ws://localhost/sync", &websocket.DialOptions{HTTPClient: f.client, Subprotocols: []string{protocol}}); err == nil {
		t.Fatal("anonymous socket admitted")
	}
	c := f.dialReader(t, granted["token"].(string))
	epoch := granted["epoch"].(string)
	send := func(c *websocket.Conn, kind string, fields object) {
		t.Helper()
		fields["version"], fields["space"], fields["page"], fields["epoch"], fields["type"] = 1, f.Space(), id(1), epoch, kind
		must(t, c.Write(t.Context(), websocket.MessageText, wire(t, fields)))
	}
	opened := 0
	catchup := func(c *websocket.Conn, principal any) bool {
		t.Helper()
		opened = 0
		send(c, "hello", object{"device": principal, "membershipRevision": "0", "cursors": []any{}})
		linked := false
		for range 15 {
			out := receive(t, c, "catchup")
			list, _ := out["wraps"].([]any)
			for _, w := range list {
				raw, _ := colabmodel.Binary(w.(string), 2048)
				wrap, err := colabmodel.ParseWrapJSON(raw)
				must(t, err)
				h, err := wrap.Header()
				must(t, err)
				if h.RecipientKind == "link" && h.RecipientID == link && h.Epoch == epoch {
					keys, err := colabmodel.DeriveLinkKeys(seed, f.Space(), link)
					must(t, err)
					if _, err = wrap.Open(h, keys.Recipient(), f.owner.Key.OwnerPublic()); err != nil {
						t.Fatal("link wrap does not open", err)
					}
					opened++
				}
				linked = linked || h.RecipientKind == "link" && h.RecipientID == link
			}
			send(c, "ack", object{"cursors": []any{}})
			if out["more"] == false {
				return linked
			}
		}
		t.Fatal("unbounded catch-up")
		return false
	}
	if !catchup(c, granted["principal"]) {
		t.Fatal("catch-up carried no link wrap")
	}
	// It reads page files over its own object channel: the request reaches
	// the channel (none is mounted here), not a denial.
	checkObjectRead := func(conn *websocket.Conn, requestID string) {
		t.Helper()
		send(conn, "object", object{"requestId": requestID, "request": object{}})
		got := receive(t, conn, "object-result")
		if got["requestId"] != requestID || got["result"].(object)["error"].(object)["code"] != "no-object-channel" {
			t.Fatal(got)
		}
	}
	checkObjectRead(c, id(71))
	// A reader stores nothing.
	send(c, "savestatus", object{"operationId": id(70)})
	if got := receive(t, c, "error"); got["code"] != "DENIED" {
		t.Fatal(got)
	}
	// Reset: the old link ends, and the next write gives the page a key that only
	// the replacement has.
	old := r
	seed[0] = 6
	ack := f.manage(t, "link.remove", object{"linkId": link, "pages": []string{id(1)}, "replacement": object{"linkId": id(51), "role": "viewer", "pages": []string{id(1)}, "seed": encode(seed[:])}})
	f.session(t, old, 403)
	head := ack["membershipHead"].(object)
	hash, _ := colabmodel.Binary(head["statementHash"].(string), 32)
	link = id(51)
	chain, err := colabmodel.LinkDeviceChain(seed, f.Space(), link, head["revision"].(string), [32]byte(hash), colabmodel.LinkDoor)
	must(t, err)
	rawChain, err := chain.JSON()
	must(t, err)
	_, signSeed, err := colabmodel.LinkDevice(seed, f.Space(), link, colabmodel.LinkDoor)
	must(t, err)
	r = linkReader{rawChain, ed25519.NewKeyFromSeed(signSeed[:])}
	_, err = f.owner.FreshKey(t.Context(), id(1))
	must(t, err)
	fresh := f.session(t, r, 200)
	if fresh["epoch"] == epoch {
		t.Fatal("reset did not advance the epoch")
	}
	epoch = fresh["epoch"].(string)
	c3 := f.dialReader(t, fresh["token"].(string))
	if !catchup(c3, fresh["principal"]) || opened != 1 {
		t.Fatal("the replacement link cannot open the current epoch", opened)
	}
	second := f.session(t, r, 200)
	c2 := f.dialReader(t, second["token"].(string))
	catchup(c2, second["principal"])
	send(c2, "subscribe", object{"cursors": []any{}})
	// Subscribe has no reply. Wait for the next ordered response so removal
	// closes an idle reader instead of racing an in-flight request's DENIED.
	checkObjectRead(c2, id(72))
	f.manage(t, "link.remove", object{"linkId": link, "pages": []string{id(1)}, "replacement": nil})
	readCtx, done := context.WithTimeout(t.Context(), 5*time.Second)
	defer done()
	if _, _, err := c2.Read(readCtx); err == nil || readCtx.Err() != nil {
		t.Fatal("a removed link's socket stayed open", err)
	}
	f.session(t, r, 403)
}

func TestPublicReaderDeniesAppendBeforeDecodingEnvelope(t *testing.T) {
	f := start(t)
	f.create(t)
	f.manage(t, "page.share", object{"pageId": id(1), "mode": "public"})
	post := func(path string, body object) object {
		raw := f.request(t, "POST", path, wire(t, body), nil, 200)
		var out object
		must(t, json.Unmarshal(raw, &out))
		return out
	}
	challenge := post(readerChallengePath, object{"kind": "public", "page": id(1), "space": f.Space()})
	session := post(readerSessionPath, object{"kind": "public", "challengeId": challenge["challengeId"]})
	c := f.dialReader(t, session["token"].(string))
	msg := object{"version": 1, "space": f.Space(), "page": id(1), "epoch": session["epoch"], "type": "append", "streamId": session["principal"], "seq": "1", "envelopeHash": encode(make([]byte, 32)), "envelope": object{"objectId": strings.Repeat("0", 64)}}
	must(t, c.Write(t.Context(), websocket.MessageText, wire(t, msg)))
	if got := receive(t, c, "error"); got["code"] != "DENIED" {
		t.Fatal(got)
	}
}

func TestNarrowingOtherPageEndsIdleLinkReader(t *testing.T) {
	f := start(t)
	f.create(t)
	f.managePage(t, id(10), "page.create", object{"pageId": id(10), "title": "Second", "source": "second"})
	pages := []string{id(1), id(10)}
	for _, pageID := range pages {
		f.managePage(t, pageID, "page.share", object{"pageId": pageID, "mode": "link"})
	}
	r := f.addPagesLink(t, id(50), [32]byte{5}, pages)
	g := f.session(t, r, 200)
	c := f.dialReader(t, g["token"].(string))
	f.send(t, c, "hello", object{"device": g["principal"], "membershipRevision": "0", "cursors": []any{}})
	for i := 0; ; i++ {
		if i == 15 {
			t.Fatal("unbounded catch-up")
		}
		got := receive(t, c, "catchup")
		f.send(t, c, "ack", object{"cursors": []any{}})
		if got["more"] == false {
			break
		}
	}
	f.send(t, c, "subscribe", object{"cursors": []any{}})
	// Drain the preceding acknowledgments and subscription before revocation.
	f.send(t, c, "object", object{"requestId": id(71), "request": object{}})
	receive(t, c, "object-result")
	f.managePage(t, id(10), "page.share", object{"pageId": id(10), "mode": "private"})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, _, err := c.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("revoked reader remained connected", err)
	}
	f.session(t, r, 403)
}

func TestArchiveAndRestoreResyncOnlyTheAffectedPage(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	f.managePage(t, id(10), "page.create", object{"pageId": id(10), "title": "Other", "source": "other"})
	for _, action := range []string{"page.archive", "page.unarchive"} {
		tabs := []*websocket.Conn{f.dial(t, 4), f.dial(t, 4)}
		for _, c := range tabs {
			f.hello(t, c, 4)
			f.send(t, c, "usage", object{})
			receive(t, c, "usageresult")
		}
		f.managePage(t, id(10), action, object{"pageId": id(10)})
		for _, c := range tabs {
			f.send(t, c, "usage", object{})
			receive(t, c, "usageresult")
		}
		f.manage(t, action, object{"pageId": id(1)})
		for _, c := range tabs {
			if got := receive(t, c, "error"); got["code"] != "RESYNC_REQUIRED" || got["page"] != id(1) {
				t.Fatal(action, got)
			}
		}
		snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, id(1))
		must(t, err)
		if snap.Authority.Policy.Archived != (action == "page.archive") {
			t.Fatal("wrong stored policy after", action)
		}
	}
}

func TestWideningAsksLiveOwnerToResyncBeforeAppending(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	f.managePage(t, id(10), "page.create", object{"pageId": id(10), "title": "Other", "source": "other"})
	c := f.dial(t, 4)
	f.hello(t, c, 4)
	// An unrelated widening must not interrupt this page.
	f.managePage(t, id(10), "page.share", object{"pageId": id(10), "mode": "link"})
	f.send(t, c, "usage", object{})
	receive(t, c, "usageresult")
	snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, id(1))
	must(t, err)
	header := colabmodel.ObjectContext{Space: f.Space(), Page: id(1), Epoch: "1", Kind: "update", Namespace: "own", AuthorDevice: id(4), MembershipRevision: number(snap.Authority.Head.Revision), StreamSeq: "1"}
	update, err := colabmodel.SealObject(header, snap.Secret, [32]byte{4}, []byte("pending"))
	must(t, err)
	hash, err := update.Hash()
	must(t, err)
	f.manage(t, "page.share", object{"pageId": id(1), "mode": "link"})
	if got := receive(t, c, "error"); got["code"] != "RESYNC_REQUIRED" {
		t.Fatal("missing notice before append", got)
	}
	f.send(t, c, "append", object{"streamId": id(4), "seq": "1", "envelopeHash": encode(hash[:]), "envelope": encode(update.Bytes())})
	if got := receive(t, c, "error"); got["code"] != "RESYNC_REQUIRED" {
		t.Fatal(got)
	}
	after, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, id(1))
	must(t, err)
	if after.Streams[id(4)] != nil {
		t.Fatal("accepted an append sealed before the share change")
	}
}

// #8544: hold a replacement hello at a full window like a browser waiting
// for the membership log lock. A link change must not become frame nine.
func TestLinkChangeDuringCatchupRespectsFrameCredit(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	writer := f.dial(t, 4)
	for range frameWindow {
		f.send(t, writer, "work", object{"operationId": newTestID(t), "action": "subpage.create", "body": object{"title": "Page"}})
		if got := receive(t, writer, "workresult"); got["state"] != "committed" {
			t.Fatal(got)
		}
	}
	f.manage(t, "page.share", object{"pageId": id(1), "mode": "link"})
	stall := func() *websocket.Conn {
		c := f.dial(t, 4)
		f.send(t, c, "hello", object{"device": id(4), "membershipRevision": "0", "cursors": []any{}})
		for range frameWindow {
			if receive(t, c, "catchup")["more"] != true {
				t.Fatal("fixture did not fill the catchup window")
			}
		}
		return c
	}
	same, rotated := stall(), stall()
	f.addLink(t, id(50), [32]byte{5})
	ack := func(c *websocket.Conn) { f.send(t, c, "ack", object{"cursors": []any{}}) }
	// This tab drains its snapshot. The next credit pays for the notice.
	for more := true; more; {
		ack(same)
		more = receive(t, same, "catchup")["more"] == true
	}
	ack(same)
	if got := receive(t, same, "error"); got["code"] != "RESYNC_REQUIRED" {
		t.Fatal(got)
	}
	// The other tab still owes its first ACK. Rotation supersedes the
	// queued notice and must prevent any further old-epoch data.
	f.manage(t, "link.remove", object{"linkId": id(50), "pages": []string{id(1)}, "replacement": nil})
	_, err := f.owner.FreshKey(t.Context(), id(1))
	must(t, err)
	ack(rotated)
	if got := receive(t, rotated, "error"); got["code"] != "STALE_EPOCH" || got["epoch"] != "1" {
		t.Fatal(got)
	}
	ctx, cancel := context.WithTimeout(t.Context(), receiveWait)
	defer cancel()
	if _, _, err := rotated.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("stale catchup remained open or sent another frame", err)
	}
}

func TestLinkRemovalDirectsLiveOwnerToReopen(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	c := f.dial(t, 4)
	f.hello(t, c, 4)
	f.send(t, c, "usage", object{})
	receive(t, c, "usageresult")
	// The owner already has the private page open. Widening and adding
	// a link leave its epoch intact, so this socket must survive both.
	f.manage(t, "page.share", object{"pageId": id(1), "mode": "link"})
	if got := receive(t, c, "error"); got["code"] != "RESYNC_REQUIRED" {
		t.Fatal("missing share notice", got)
	}
	f.addLink(t, id(50), [32]byte{5})
	if got := receive(t, c, "error"); got["code"] != "RESYNC_REQUIRED" {
		t.Fatal("missing link notice", got)
	}
	f.send(t, c, "usage", object{})
	receive(t, c, "usageresult")
	f.manage(t, "link.remove", object{"linkId": id(50), "pages": []string{id(1)}, "replacement": nil})
	if got := receive(t, c, "error"); got["code"] != "RESYNC_REQUIRED" {
		t.Fatal("missing removal notice", got)
	}
	// The page keeps its key until somebody writes to it.
	f.send(t, c, "save", object{"operationId": id(82), "source": encode([]byte("next")), "baseSha256": digest([]byte("first")), "sourceSha256": digest([]byte("next"))})
	if got := receive(t, c, "error"); got["code"] != "STALE_EPOCH" || got["epoch"] != "1" {
		t.Fatal(got)
	}
	catalog, err := f.Catalog(t.Context())
	must(t, err)
	if catalog.Pages[0].Epoch != "2" {
		t.Fatal("missing new owner epoch")
	}
}

func TestOwnerAnnotationAfterUnrelatedPageCreation(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	c := f.dial(t, 4)
	f.hello(t, c, 4)
	ctx := t.Context()
	snap, err := f.owner.Store.Snapshot(ctx, f.owner.Key, id(1))
	must(t, err)
	header := colabmodel.ObjectContext{Space: f.Space(), Page: id(1), Epoch: "1", Kind: "update", Namespace: "own", AuthorDevice: id(4), MembershipRevision: number(snap.Authority.Head.Revision), StreamSeq: "1"}
	update, err := colabmodel.SealObject(header, snap.Secret, [32]byte{4}, []byte("annotation"))
	must(t, err)
	hash, err := update.Hash()
	must(t, err)
	f.managePage(t, id(10), "page.create", object{"pageId": id(10), "title": "Elsewhere", "source": "other"})
	f.send(t, c, "append", object{"streamId": id(4), "seq": "1", "envelopeHash": encode(hash[:]), "envelope": encode(update.Bytes())})
	if got := receive(t, c, "receipt"); got["envelopeHash"] != encode(hash[:]) {
		t.Fatal(got)
	}
	if got := receive(t, c, "broadcast"); got["envelope"] != encode(update.Bytes()) {
		t.Fatal(got)
	}
	after, err := f.owner.Store.Snapshot(ctx, f.owner.Key, id(1))
	must(t, err)
	if after.Authority.Head.Revision != snap.Authority.Head.Revision+1 || after.Streams[id(4)].Hash != hash {
		t.Fatal("missing signed annotation")
	}
}
