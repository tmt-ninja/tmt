package serve

import (
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// The owner's browser on another machine makes, ends and shares pages of a hub.
// On any other space it does not, and nowhere does it reach the rest.
func TestTheOwnersBrowserManagesThePagesOfAHubOnly(t *testing.T) {
	core, dir := guestRemote(t)
	f := typedFixture(t)
	f.core = core
	seed := [32]byte{5}
	now := uint64(time.Now().UnixMilli())
	h := remoteOwner(t, 5, func(c *colabstore.DeviceContext) { c.Manages = true })
	reader := remoteOwner(t, 5, nil)
	f.request(t, "POST", "/api/devices/register", wire(t, colabstore.Registration{ID: id(5), Sign: proof("sign", colabmodel.SigningPublicKey(seed), now), Enc: proof("enc", [32]byte{7}, now)}), h, 200)
	number := 200
	ask := func(as http.Header, page, operation string, payload object, want int) object {
		t.Helper()
		number++
		raw := wire(t, payload)
		at := uint64(time.Now().UnixMilli())
		r := colabmodel.ManagementRequest{Space: f.Space(), Page: page, OperationID: id(number), Operation: operation, Payload: raw, SenderDevice: id(5), IssuedAt: at, ExpiresAt: at + 60_000}
		if operation == "page.delete" {
			r.ExpectedRevision = "1"
		}
		if operation == "page.new" {
			r.Payload = wire(t, func() object { payload["pageId"] = newPageID(f.Space(), r.OperationID); return payload }())
		}
		input, err := r.Encode()
		must(t, err)
		body := wire(t, object{"request": encode(input), "payload": encode(r.Payload), "signature": encode(ed25519.Sign(ed25519.NewKeyFromSeed(seed[:]), input))})
		var got object
		if raw := f.request(t, "POST", BrowserManagementPath, body, as, want); len(raw) > 0 {
			must(t, json.Unmarshal(raw, &got))
		}
		return got
	}
	manages := func(as http.Header) any {
		var session object
		must(t, json.Unmarshal(f.request(t, "GET", "/api/session", nil, as, 200), &session))
		return session["manages"]
	}
	if got := manages(h); got != "none" {
		t.Fatal(got)
	}
	ask(h, id(1), "guest.read", object{}, 403)
	f.request(t, "GET", "/api/templates", nil, h, 403)

	must(t, f.StartHub(t.Context()))
	f.request(t, "GET", "/api/templates", nil, h, 200)
	if got := manages(h); got != "pages" {
		t.Fatal(got)
	}
	if got := manages(device(t, 4)); got != nil {
		t.Fatal("a browser of this machine has no limit to name", got)
	}
	if got := ask(h, id(1), "guest.invite", object{"name": "Sam"}, 200); got["url"] == nil {
		t.Fatal(got)
	}
	// Remote learns which device asked, and lists it.
	if asked, err := os.ReadFile(filepath.Join(dir, "asked")); err != nil || !strings.Contains(string(asked), "members invite Sam --role user --json --by "+id(5)+"\n") {
		t.Fatal(string(asked), err)
	}
	made := ask(h, colabmodel.SpaceScopePage, "page.new", object{"title": "Plan", "kind": "blocks"}, 200)
	if title, _ := f.read(t, made["pageId"].(string)).Content["meta"].(object)["title"].(string); title != "Plan" {
		t.Fatal(made)
	}
	// An agent of this machine is no part of it, and neither is the rest.
	ask(h, colabmodel.SpaceScopePage, "page.new", object{"title": "Plan", "kind": "blocks", "creator": object{"id": id(9), "name": "helper"}}, 403)
	for _, operation := range []string{"page.pin", "page.projects", "page.delete"} {
		ask(h, id(1), operation, object{}, 403)
	}
	for _, operation := range []string{"page.delete", "unknown", "", "template.default", "page.share", "page.history", "retention.set", "epoch.advance", "link.add", "link.remove"} {
		if hubManagerOperation(operation, []byte("{}")) {
			t.Error(operation)
		}
	}
	for _, path := range []string{"/api/storage", "/api/storage/reclaim", "/api/work-activity", projectSettingPath, ManagementPath, libraryIntakePath} {
		f.request(t, "POST", path, []byte("{}"), h, 403)
	}
	// Confirming a browser is not enough: the owner gives this right to one device.
	if got := manages(reader); got != "none" {
		t.Fatal(got)
	}
	f.request(t, "GET", "/api/templates", nil, reader, 403)
	ask(reader, id(1), "guest.read", object{}, 403)
	// Nobody else of the network gets the route.
	for name, change := range map[string]func(*colabstore.DeviceContext){
		"not confirmed": func(c *colabstore.DeviceContext) { c.Confirmed, c.Manages = false, true },
		"a guest": func(c *colabstore.DeviceContext) {
			c.Owner, c.MemberRole, c.Confirmed, c.Manages = false, "user", false, true
		},
	} {
		t.Log(name)
		ask(remoteOwner(t, 5, change), id(1), "guest.read", object{}, 403)
	}
}
