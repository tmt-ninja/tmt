package serve

import (
	"encoding/json"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
)

// keepsBoard makes the page that keeps the whiteboard of a page's Chat.
func (f *fixture) keepsBoard(t *testing.T, n int, from string) {
	t.Helper()
	must(t, f.owner.CreateIn(t.Context(), id(n), page.Writer(f.local), object{"html": "", "blocks": object{},
		"meta": object{"title": "Plan", "pageType": "blocks", "board": object{"page": from, "conversation": "chat"}}}, ""))
}

func TestThePageOfAWhiteboardIsNotShared(t *testing.T) {
	f := boardFixture(t)
	f.keepsBoard(t, 9, id(1))
	c, err := f.Catalog(t.Context())
	must(t, err)
	code, raw, err := Post(t.Context(), f.root, ManagementPath, wire(t, Management{Space: f.Space(), Page: id(9), Revision: c.Revision, ID: newTestID(t),
		Operation: "page.share", Payload: encode(wire(t, object{"pageId": id(9), "mode": "link"}))}))
	must(t, err)
	var got struct{ Code string }
	must(t, json.Unmarshal(raw, &got))
	if code != 409 || got.Code != "COLAB_SHARE_BOARD" {
		t.Fatal(code, string(raw))
	}
	f.managePage(t, id(1), "page.share", object{"pageId": id(1), "mode": "link"}) // the page it came from is one like any other
}

// A new epoch writes the whole page again, and must not lose what it keeps.
func TestThePageOfAWhiteboardGoesIntoANewEpoch(t *testing.T) {
	f := boardFixture(t)
	f.keepsBoard(t, 9, id(1))
	f.managePage(t, id(9), "epoch.advance", object{"pageId": id(9)})
	v, err := f.owner.Read(t.Context(), id(9))
	must(t, err)
	if kept, _ := v.Content["meta"].(object)["board"].(object); kept["page"] != id(1) || kept["conversation"] != "chat" {
		t.Fatal(v.Content)
	}
}
