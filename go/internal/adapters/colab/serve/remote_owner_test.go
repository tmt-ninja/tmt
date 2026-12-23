package serve

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

func remoteOwner(t *testing.T, n int, change func(*colabstore.DeviceContext)) http.Header {
	t.Helper()
	key := colabmodel.SigningPublicKey([32]byte{9})
	c := colabstore.DeviceContext{ID: id(n), Revision: 1, Owner: true, Name: "Laptop", Origin: "https://desk.example.ts.net",
		PublicKey: encode(key[:]), Kind: "browser", MemberID: id(70), MemberRole: "owner", MemberKind: "person", Confirmed: true}
	if change != nil {
		change(&c)
	}
	return http.Header{"Tmt-Device-Context": {string(wire(t, c))}}
}

func (f *fixture) dialAs(t *testing.T, h http.Header) *websocket.Conn {
	t.Helper()
	conn, _, err := websocket.Dial(t.Context(), "ws://localhost/sync", &websocket.DialOptions{HTTPClient: f.client, HTTPHeader: h, Subprotocols: []string{protocol}})
	must(t, err)
	t.Cleanup(func() { conn.CloseNow() })
	return conn
}

func TestRemoteOwnerWorksOnPagesOnly(t *testing.T) {
	f := start(t)
	f.create(t)
	now := uint64(time.Now().UnixMilli())
	req := wire(t, colabstore.Registration{ID: id(5), Sign: proof("sign", colabmodel.SigningPublicKey([32]byte{5}), now), Enc: proof("enc", [32]byte{7}, now)})
	const register = "/api/devices/register"
	for name, change := range map[string]func(*colabstore.DeviceContext){
		"not confirmed": func(c *colabstore.DeviceContext) { c.Confirmed = false },
		"a user":        func(c *colabstore.DeviceContext) { c.Owner, c.MemberRole = false, "user" },
		"an agent": func(c *colabstore.DeviceContext) {
			c.Owner, c.MemberRole, c.MemberKind, c.Kind = false, "user", "agent", "cli"
		},
		"no member":            func(c *colabstore.DeviceContext) { c.MemberID, c.MemberRole, c.MemberKind = "", "", "" },
		"a loopback origin":    func(c *colabstore.DeviceContext) { c.Origin = "http://localhost" },
		"a command-line owner": func(c *colabstore.DeviceContext) { c.Kind = "cli" },
	} {
		t.Log(name)
		f.request(t, "POST", register, req, remoteOwner(t, 5, change), 403)
	}
	h := remoteOwner(t, 5, nil)
	f.request(t, "POST", register, req, h, 200)
	// The registration belongs to this member at this origin.
	f.request(t, "POST", register, req, device(t, 5), 403)
	f.request(t, "POST", register, req, remoteOwner(t, 5, func(c *colabstore.DeviceContext) { c.Origin = "https://other.example" }), 403)
	f.request(t, "POST", register, req, remoteOwner(t, 5, func(c *colabstore.DeviceContext) { c.MemberID = id(71) }), 403)

	f.request(t, "GET", "/api/pages", nil, h, 200)
	f.request(t, "GET", "/api/session", nil, h, 200)
	storage := wire(t, object{"version": 1, "page": id(1), "dryRun": true})
	for _, path := range []string{BrowserManagementPath, "/api/storage", "/api/storage/reclaim", "/api/work-facts", "/api/work-activity",
		orderPath, projectSettingPath, libraryIntakePath, libraryLookupPath, ManagementPath, local + "storage"} {
		f.request(t, "POST", path, storage, h, 403)
	}
	f.request(t, "GET", "/api/templates", nil, h, 403)

	var c colabstore.DeviceContext
	must(t, json.Unmarshal([]byte(h.Get("Tmt-Device-Context")), &c))
	if _, err := f.owner.Store.ManagementSigner(t.Context(), f.owner.Key, c); err != colabstore.ErrDenied {
		t.Fatalf("management signer = %v", err)
	}

	conn := f.dialAs(t, h)
	tab := f.openTab(t, conn, id(5))
	f.saveText(t, conn, 5, "first", "second")
	tab.next("saveresult")
	if got, _ := f.read(t, id(1)).Content["html"].(string); got != "second" {
		t.Fatalf("page = %q", got)
	}
	p := &peer{server: f.Server, device: c}
	sc := scope{Space: f.Space(), Page: id(1), Epoch: "1"}
	for _, bad := range []frame{{Type: "compact"}, {Type: "usage"}, {Type: "metadata", Action: "page.set"}, {Type: "metadata", Action: "creator.set"},
		{Type: "metadata", Action: "question.agent"}, {Type: "metadata", Action: "template.clear"}, {Type: "work", Action: "subpage.create"}, {Type: "unknown"}} {
		bad.scope = sc
		if err := p.admitFrame(t.Context(), bad); err != colabstore.ErrDenied {
			t.Fatalf("%s %s = %v", bad.Type, bad.Action, err)
		}
	}
	for _, good := range []frame{{Type: "append"}, {Type: "save"}, {Type: "metadata", Action: "page.title"}} {
		good.scope = sc
		must(t, p.admitFrame(t.Context(), good))
	}

	f.revoke(t, 5)
	f.request(t, "GET", "/api/pages", nil, h, 403)
	if _, _, err := websocket.Dial(t.Context(), "ws://localhost/sync", &websocket.DialOptions{HTTPClient: f.client, HTTPHeader: h, Subprotocols: []string{protocol}}); err == nil {
		t.Fatal("a revoked browser connected")
	}
}

// Real frames through the socket: what a frame carries is refused as well, and
// the page stays as it was.
func TestRemoteOwnerFramesCannotCarryWhatTheListsRefuse(t *testing.T) {
	carriedRefusals(t, typedFixture(t))
}

// The same frames on the way that a network browser takes: Remote's mount for
// the owner only, over a TCP connection.
func TestRemoteOwnerFramesThroughTheOwnersMount(t *testing.T) {
	f := typedFixture(t)
	const origin, prefix = "https://desk.example.ts.net", "/r/test"
	browser := &mountedBrowser{state: session.NewState(time.Now), device: session.DeviceContext{DeviceID: id(5), GrantRevision: 1, Name: "Laptop", Origin: origin,
		PublicKey: colabmodel.SigningPublicKey([32]byte{9}), Kind: "browser", MemberID: id(70), MemberRole: "owner", MemberKind: "person", Confirmed: true}}
	mounts := mount.New(mount.Config{Root: f.root, Origin: origin, Prefix: prefix, OwnerOnly: true, Sessions: browser})
	door := httptest.NewServer(mounts)
	t.Cleanup(func() { mounts.Shutdown(); door.Close() })
	f.client = &http.Client{Transport: mountTransport{door.Listener.Addr().String(), origin, mounts.Base() + "colab"}}
	carriedRefusals(t, f)
	if browser.asked.Load() == 0 {
		t.Fatal("no request came through the mount")
	}
}

type mountedBrowser struct {
	device session.DeviceContext
	state  *session.State
	asked  atomic.Int32
}

func (b *mountedBrowser) ContextFor(_ context.Context, cookie, _ *string) (session.Admitted, bool) {
	if cookie == nil || *cookie != "tmt_door=owner" {
		return session.Admitted{}, false
	}
	b.asked.Add(1)
	return session.Admitted{Session: b.state, Context: b.device}, true
}

// mountTransport sends a request for the serve to its mount, with the browser's
// cookie in place of the device context, which only the mount may state.
type mountTransport struct{ address, origin, base string }

func (m mountTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.URL.Host, r.URL.Path = m.address, m.base+r.URL.Path
	r.Host = strings.TrimPrefix(m.origin, "https://")
	r.Header.Del("Tmt-Device-Context")
	r.Header.Set("Cookie", "tmt_door=owner")
	r.Header.Set("Origin", m.origin)
	return http.DefaultTransport.RoundTrip(r)
}

func carriedRefusals(t *testing.T, f *fixture) {
	t.Helper()
	const question = 21
	f.command(t, object{"op": "insert", "id": id(question), "type": "question", "text": "Ship?", "props": object{"kind": "single", "description": "Pick one.", "choices": []any{"a", "b"}, "agent": "Kim"}})
	f.command(t, object{"op": "insert", "id": id(22), "type": "todo", "text": "Check"})
	now := uint64(time.Now().UnixMilli())
	h := remoteOwner(t, 5, nil)
	f.request(t, "POST", "/api/devices/register", wire(t, colabstore.Registration{ID: id(5), Sign: proof("sign", colabmodel.SigningPublicKey([32]byte{5}), now), Enc: proof("enc", [32]byte{7}, now)}), h, 200)

	seal := func(kind, namespace string, previous [32]byte) (object, [32]byte) {
		t.Helper()
		snap := f.snapshot(t)
		c := colabmodel.ObjectContext{Space: f.Space(), Page: id(1), Epoch: number(snap.Authority.Policy.Epoch), Kind: kind, Namespace: namespace,
			AuthorDevice: id(5), MembershipRevision: number(snap.Authority.PageHead.Revision), StreamSeq: "1", PrevHash: previous}
		o, err := colabmodel.SealObject(c, snap.Secret, [32]byte{5}, []byte{0, 0}) // an empty Yjs update
		must(t, err)
		hash, err := o.Hash()
		must(t, err)
		return object{"streamId": id(5), "seq": "1", "envelopeHash": encode(hash[:]), "envelope": encode(o.Bytes())}, hash
	}
	batch := func(op object) object {
		return object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{op}}}
	}
	revision := f.snapshot(t).Revision
	joined := func() (*openTab, pageJoined) {
		t.Helper()
		tab := f.openTab(t, f.dialAs(t, h), id(5))
		return tab, tab.join(colabmodel.NewGeneratedID(), true)
	}
	agent := func(page *colabschema.PageState) any {
		return page.Blocks[id(question)].(object)["props"].(object)["agent"]
	}
	unchanged := func(name string) {
		t.Helper()
		_, now := joined()
		if got := f.snapshot(t).Revision; got != revision || now.Page == nil || agent(now.Page) != "Kim" || now.Page.Meta["creator"] != nil || now.Page.Meta["owner"] != nil {
			t.Fatalf("%s changed the page: revision %s, was %s, %v", name, got, revision, now.Page)
		}
	}

	// The serve closes the connection right after this answer.
	denied := func(tab *openTab) any {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), receiveWait)
		defer cancel()
		for {
			_, raw, err := tab.c.Read(ctx)
			must(t, err)
			var f object
			must(t, json.Unmarshal(raw, &f))
			if f["type"] == "error" {
				return f["code"]
			}
			if f["type"] == "receipt" || f["type"] == "page-changed" {
				t.Fatalf("accepted: %.320s", raw)
			}
		}
	}

	update, _ := seal("update", "content", [32]byte{})
	checkpoint, _ := seal("checkpoint", "content", [32]byte{1})
	for name, fields := range map[string]object{"content update": update, "content checkpoint": checkpoint} {
		tab, _ := joined()
		tab.put("append", fields)
		if got := denied(tab); got != "DENIED" {
			t.Fatalf("%s = %v", name, got)
		}
		unchanged(name)
	}
	who := object{"id": id(90), "name": "Kim"}
	for name, edit := range map[string]object{
		"page owner":     {"kind": "workfields", "action": "page.set", "body": object{"owner": who}},
		"page agent":     {"kind": "workfields", "action": "page.set", "body": object{"agent": who}},
		"creator":        {"kind": "creator", "action": "creator.set", "body": object{"agent": who}},
		"question agent": {"kind": "questions", "action": "question.agent", "body": object{"id": id(question), "agent": who}},
		"title":          {"kind": "title", "action": "page.title", "body": object{"title": "Other"}},
	} {
		tab, _ := joined()
		tab.send(colabschema.PageOp{Edit: edit})
		if got := denied(tab); got != "DENIED" {
			t.Fatalf("%s = %v", name, got)
		}
		unchanged(name)
	}

	tab, _ := joined()
	for name, op := range map[string]object{
		"set the agent":   {"op": "props", "id": id(question), "set": object{"agent": "Pat"}},
		"clear the agent": {"op": "props", "id": id(question), "unset": []any{"agent"}},
		"add a question":  {"op": "insert", "id": id(23), "type": "question", "text": "New?", "props": object{"kind": "short", "description": "Say.", "agent": "Pat"}},
		"turn into one":   {"op": "retype", "id": id(typedBlock), "type": "question", "props": object{"kind": "short", "description": "Say.", "agent": "Pat"}},
	} {
		tab.put("blocks", object{"operationId": colabmodel.NewGeneratedID(), "ops": []any{op}})
		if got := tab.next("blocksresult"); got["state"] != "rejected" || got["code"] != "COLAB_INVALID" {
			t.Fatalf("%s by blocks = %v", name, got)
		}
		tab.send(colabschema.PageOp{Edit: batch(op)})
		if got := tab.next("page-refused"); got["code"] != "COLAB_INPUT_INVALID" || got["message"] == "" {
			t.Fatalf("%s by page-change = %v", name, got)
		}
		tab.number--
		unchanged(name)
	}

	// The same connection still edits, and its own statements are taken.
	tab.send(colabschema.PageOp{Edit: batch(object{"op": "props", "id": id(22), "set": object{"assignee": "Pat"}})})
	if got := tab.changed(); len(got.Ops) == 0 {
		t.Fatalf("assignee = %v", got)
	}
	own, hash := seal("update", "own", [32]byte{})
	tab.put("append", own)
	tab.next("receipt")
	combined, _ := seal("checkpoint", "own", hash)
	tab.put("append", combined)
	tab.next("receipt")
}
