package serve

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/boardowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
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

// keepAs makes the page of a drawn board as the serve will.
func (f *fixture) keepAs(t *testing.T, n int, from, conversation string) {
	t.Helper()
	set, err := f.openBoards(t.Context())
	must(t, err)
	_, err = set.Keep(t.Context(), from, conversation, id(n), func(string) error { f.keepsBoard(t, n, from); return nil })
	must(t, err)
}

func (tab *openTab) refused(t *testing.T, want string) {
	t.Helper()
	if got := tab.next("board-refused"); got["code"] != want {
		t.Fatal(got)
	}
}

func TestAPageShowsTheWhiteboardThatItKeeps(t *testing.T) {
	f := boardFixture(t)
	f.register(t, 5)
	ann := f.boardTab(t, 4)
	ann.joinBoard("chat", id(41), "0")
	ann.draws("chat", 1, boxNamed("a"))
	ann.sees()

	// A page that only says so gets no board.
	f.keepsBoard(t, 8, id(1))
	bob := f.boardTabOn(t, 5, id(8))
	bob.put("board-join", object{"board": "chat", "writer": id(51), "fresh": true, "from": "0"})
	bob.refused(t, "COLAB_STATE_MISSING")

	f.keepAs(t, 9, id(1), "chat")
	bob = f.boardTabOn(t, 5, id(9))
	if got := bob.joinBoard("chat", id(51), "0"); got.Items["a"] == nil {
		t.Fatalf("%+v", got)
	}
	bob.draws("chat", 1, boxNamed("b"))
	bob.sees()
	ann.sees() // it is one board
	f.managePage(t, id(9), "page.archive", object{"pageId": id(9)})
	ann.draws("chat", 2, boxNamed("c"))
	ann.refused(t, "COLAB_PAGE_ARCHIVED")
	f.managePage(t, id(9), "page.unarchive", object{"pageId": id(9)})
	f.managePage(t, id(1), "page.delete", object{"pageId": id(1)})
	set := f.openedBoards()
	if left, err := set.Check(t.Context()); err != nil || len(left) != 1 {
		t.Fatal("the kept board went with the old page", left, err)
	}
	f.managePage(t, id(9), "page.delete", object{"pageId": id(9)})
	if left, err := set.Check(t.Context()); err != nil || len(left) != 0 {
		t.Fatal(left, err)
	}
}

func TestAKeptWhiteboardIsExported(t *testing.T) {
	f := boardFixture(t)
	ann := f.boardTab(t, 4)
	ann.joinBoard("chat", id(41), "0")
	value := append([]byte("\x89PNG\r\n\x1a\n"), "picture"...)
	ann.put("board-file-add", ann.sendsPart("chat", value, 0))
	ann.next("board-file-added")
	file := boardowner.FileID(value)
	ann.draws("chat", 1, object{"id": "p", "put": object{"id": "p", "kind": "picture", "file": file, "at": []int{0, 0, 40, 30}, "order": "a1", "name": "<Shot>"}})
	ann.sees()
	ann.draws("chat", 2, boxNamed("a"))
	ann.sees()

	// The board of a page's own Chat is no part of it, so an export of that page has none.
	if _, err := ExportBoard(t.Context(), f.root, id(1)); err == nil {
		t.Fatal("a page that keeps no whiteboard gave one")
	}
	f.keepAs(t, 9, id(1), "chat")
	board, err := ExportBoard(t.Context(), f.root, id(9))
	must(t, err)
	v, err := f.owner.Read(t.Context(), id(9))
	must(t, err)
	if _, err = v.Export(1, page.ExportAssets{RenderBlocks: page.RenderBlocksHTML}); err == nil {
		t.Fatal("exported without its whiteboard")
	}
	bundle, err := v.Export(1, page.ExportAssets{RenderBlocks: page.RenderBlocksHTML, Board: board})
	must(t, err)
	dir, err := bundle.Publish(t.TempDir())
	must(t, err)
	raw, err := os.ReadFile(filepath.Join(dir, "board", file+".png"))
	must(t, err)
	var things map[string]struct{ Kind, File string }
	must(t, json.Unmarshal(bundle.File("board.json"), &things))
	if !bytes.Equal(raw, value) || len(things) != 2 || things["p"].File != file || things["a"].Kind != "box" || bundle.File("page.html") != nil {
		t.Fatal(string(bundle.File("board.json")))
	}
	if bytes.Contains(bundle.File("board.json"), []byte(`\u003c`)) {
		t.Fatal("the browser writes other bytes")
	}
}
