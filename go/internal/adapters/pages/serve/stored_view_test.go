package serve

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// A revocation gives every writable page a new epoch, which deletes its stored
// copy. An archived page keeps its epoch and its copy, so there only admission
// stands between the copy and the device.
func TestARevokedDeviceGetsNothingFromAStoredCopy(t *testing.T) {
	first := start(t)
	first.create(t)
	live, archived := id(1), id(60)
	must(t, first.owner.Create(t.Context(), archived, first.local, object{"html": "archived text", "meta": object{"title": "Archived"}}))
	first.managePage(t, archived, "page.archive", object{"pageId": archived})
	first.register(t, 4)
	first.register(t, 5)
	for _, page := range []string{live, archived} {
		_, err := first.owner.Read(t.Context(), page)
		must(t, err)
	}
	first.Stop()
	must(t, <-first.done)

	// The next serve remembers nothing, and no child can answer it in time.
	f := serveAt(t, first.root, first.exe, "")
	db, err := sql.Open("sqlite", filepath.Join(f.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
	must(t, err)
	defer db.Close()
	stored := func(page string) (sealed []byte) {
		if err := db.QueryRowContext(t.Context(), "SELECT sealed FROM page_views WHERE page=?", page).Scan(&sealed); err != sql.ErrNoRows {
			must(t, err)
		}
		return sealed
	}
	before := map[string][]byte{live: stored(live), archived: stored(archived)}
	if before[live] == nil || before[archived] == nil {
		t.Fatal("no warm copies")
	}
	f.request(t, "POST", "/.tmt/remote/device-events", wire(t, object{"type": "device.revoked", "deviceId": id(4), "grantRevision": 2}), http.Header{"Tmt-Device-Event": {"1"}}, 200)
	_, err = f.owner.FreshKey(t.Context(), live)
	must(t, err)
	if bytes.Equal(stored(live), before[live]) {
		t.Error("the copy outlived its epoch")
	}
	if !bytes.Equal(stored(archived), before[archived]) {
		t.Fatal("the archived page has no warm copy left to refuse")
	}

	must(t, f.owner.Decoder.SetDeadline(time.Nanosecond))
	// read asks for a file the page lacks: it is refused either way, but only
	// an admitted device makes the serve open the page.
	read := func(n int) *pageFold {
		p := &peer{server: f.Server}
		must(t, json.Unmarshal([]byte(device(t, n).Get("Tmt-Device-Context")), &p.device))
		ref := colabmodel.AttachmentSelector{Kind: "document-current", AttachmentID: id(80), DescriptorHash: string(bytes.Repeat([]byte("0"), 64))}
		if _, _, err := p.objectReference(scope{f.Space(), archived, "1"})(t.Context(), ref); err == nil {
			t.Fatal("resolved a missing file")
		}
		return p.objects.fold
	}
	if fold := read(5); fold == nil || fold.view.Content["html"] != "archived text" {
		t.Fatal("the copy does not serve an admitted device")
	}
	if read(4) != nil {
		t.Error("the copy was opened for a revoked device")
	}
	f.request(t, "POST", "/api/storage", wire(t, object{"version": 1, "page": archived, "dryRun": true}), device(t, 4), 403)
	if conn, _, err := websocket.Dial(t.Context(), "ws://localhost/sync", &websocket.DialOptions{HTTPClient: f.client, HTTPHeader: device(t, 4), Subprotocols: []string{protocol}}); err == nil {
		conn.CloseNow()
		t.Error("a revoked device opened a socket")
	}
}
