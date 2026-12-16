package serve

import (
	"crypto/ed25519"
	"encoding/json"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func TestWorkFactsDecideOnlyWhatNoExternalFactCouldChange(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	f.create(t)
	seed := [32]byte{2}
	sign := ed25519.NewKeyFromSeed(seed[:])
	raw := wire(t, object{"pageId": newPageID(f.Space(), id(60)), "title": "Empty parent"})
	now := uint64(time.Now().UnixMilli())
	r := colabmodel.ManagementRequest{Space: f.Space(), Page: colabmodel.SpaceScopePage, OperationID: id(60), Operation: "page.new", Payload: raw, SenderDevice: id(2), IssuedAt: now, ExpiresAt: now + 60_000}
	input, err := r.Encode()
	must(t, err)
	f.request(t, "POST", BrowserManagementPath, wire(t, object{"request": encode(input), "payload": encode(raw), "signature": encode(ed25519.Sign(sign, input))}), device(t, 2), 200)
	blocks := newPageID(f.Space(), id(60))
	facts := func(pageID string) map[string]any {
		t.Helper()
		var out map[string]any
		must(t, json.Unmarshal(f.request(t, "POST", "/api/work-facts", wire(t, object{"pageId": pageID}), device(t, 2), 200), &out))
		return out
	}
	edit := func(op string, ops ...any) {
		_, err := Edit(t.Context(), f.root, f.Server.exe, blocks, op, func(*page.View) (colabdecoder.ContentEdit, error) {
			return colabdecoder.ContentEdit{Structured: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": ops}}}, nil
		})
		must(t, err)
	}
	// An empty block page with no pull request and no agent is discussing,
	// with the page's last activity for the details.
	got := facts(blocks)
	if got["state"] != "discussing" || got["known"] != true || got["activity"] != nil || got["lastActivityAtMs"] == nil || len(got["pulls"].([]any)) != 0 {
		t.Fatal(got)
	}
	// A waiting question needs the reader; the page's own status keeps the rest.
	edit(id(61),
		object{"op": "insert", "id": id(8), "type": "todo", "text": "Ship it"},
		object{"op": "insert", "id": id(9), "type": "question", "text": "Ready?", "after": id(8), "props": object{"kind": "short", "state": "waiting", "description": "Decide."}})
	if got = facts(blocks); got["state"] != "needs-you" || got["ownState"] != "discussing" {
		t.Fatal(got)
	}
	// Every to-do checked is done, ahead of a waiting question.
	edit(id(62), object{"op": "props", "id": id(8), "set": object{"checked": true}})
	if got = facts(blocks); got["state"] != "done" || got["ownState"] != nil {
		t.Fatal(got)
	}
	// An HTML page's to-dos need the page checker: unknown, not guessed.
	if got = facts(id(1)); got["state"] != "unknown" || got["known"] != false {
		t.Fatal(got)
	}
	f.request(t, "POST", "/api/work-facts", []byte(`{"pageId":"x"}`), device(t, 2), 400)
}
