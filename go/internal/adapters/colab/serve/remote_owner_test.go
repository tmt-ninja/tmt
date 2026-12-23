package serve

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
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
