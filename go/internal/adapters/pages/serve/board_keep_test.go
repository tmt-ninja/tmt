package serve

import (
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func (f *fixture) ownedBy(t *testing.T, pageID string, owner object) {
	t.Helper()
	must(t, nativePage{f.Server}.commit(t.Context(), pageID, func(v *page.View) (*page.Publication, error) {
		edit := colabdecoder.ContentEdit{Structured: object{"kind": "workfields", "action": "page.set", "body": object{"owner": owner}}}
		attribute(edit.Structured, f.local.ID)
		return f.owner.PrepareContent(t.Context(), v, f.local, colabmodel.NewGeneratedID(), edit)
	}))
}

func (tab *openTab) keeps(board, title string) (pageID, number string) {
	tab.t.Helper()
	tab.put("board-keep", object{"board": board, "title": title})
	got := tab.next("board-kept")
	by, _ := got["kept"].(object)
	if got["board"] != board {
		tab.t.Fatal(got)
	}
	return str(by["page"]), str(by["workNumber"])
}

func (tab *openTab) keepRefused(board, title, code string) {
	tab.t.Helper()
	tab.put("board-keep", object{"board": board, "title": title})
	if got := tab.next("board-keep-refused"); got["code"] != code {
		tab.t.Fatal(got)
	}
}

func TestAPersonKeepsAWhiteboardAsAPage(t *testing.T) {
	f := boardFixture(t)
	f.register(t, 5)
	f.ownedBy(t, id(1), object{"id": id(31), "name": "sol"})
	ann := f.boardTab(t, 4)
	ann.joinBoard("chat", id(41), "0")
	ann.keepRefused("chat", "Plan", "COLAB_INVALID") // nothing is on it
	ann.draws("chat", 1, boxNamed("a"))
	ann.sees()
	for _, title := range []string{" ", "two\nlines", strings.Repeat("x", 513)} {
		ann.keepRefused("chat", title, "COLAB_INVALID")
	}
	ann.keepRefused(id(66), "Plan", "COLAB_THREAD_GONE")

	bob := f.boardTab(t, 5)
	kept, number := ann.keeps("chat", " Plan ")
	if number == "" {
		t.Fatal("the page has no work number")
	}
	// Everybody on the page hears of it, and whoever comes later finds it.
	told, _ := bob.next("board-kept")["kept"].(object)
	if told["page"] != kept || told["workNumber"] != number {
		t.Fatal(told)
	}
	if again, _ := bob.keeps("chat", "Another name"); again != kept {
		t.Fatal("kept twice", again)
	}
	ann.next("board-kept")
	bob.put("board-join", object{"board": "chat", "writer": id(51), "fresh": true, "from": "0"})
	var joined struct {
		Kept  keptBoard
		Items object
	}
	bob.whole("board-joined", &joined)
	if joined.Kept != (keptBoard{kept, number}) || joined.Items["a"] == nil {
		t.Fatal(joined)
	}

	v, err := f.owner.Read(t.Context(), kept)
	must(t, err)
	meta, _ := v.Content["meta"].(object)
	from, _ := meta["board"].(object)
	who, _ := meta["owner"].(object)
	if meta["title"] != "Plan" || meta["pageType"] != "blocks" || from["page"] != id(1) || from["conversation"] != "chat" || who["id"] != id(31) {
		t.Fatal(meta)
	}
	// The page itself says nothing of another page.
	own := f.boardTabOn(t, 5, kept)
	own.put("board-join", object{"board": "chat", "writer": id(52), "fresh": true, "from": "0"})
	joined.Kept = keptBoard{}
	own.whole("board-joined", &joined)
	if joined.Kept != (keptBoard{}) || joined.Items["a"] == nil {
		t.Fatal(joined)
	}
	if itself, _ := own.keeps("chat", "Copy"); itself != kept {
		t.Fatal("a kept board was kept again")
	}

	f.managePage(t, id(1), "page.archive", object{"pageId": id(1)})
	f.boardTab(t, 4).keepRefused("chat", "Plan", "COLAB_PAGE_ARCHIVED")
}

func TestABrowserOverRemoteMakesNoPageOfAWhiteboard(t *testing.T) {
	if remoteOwnerFrame(frame{Type: "board-keep"}) || !remoteOwnerFrame(frame{Type: "board-change"}) {
		t.Fatal("it edits the pages that there are, and makes none")
	}
}

func TestTheBoardOfAResolvedCommentIsKept(t *testing.T) {
	f := boardFixture(t)
	f.register(t, 5)
	thread := id(77)
	f.startThread(t, otherDevice, thread)
	tab := f.boardTab(t, 4)
	tab.joinBoard(thread, id(41), "0")
	tab.draws(thread, 1, boxNamed("a"))
	tab.sees()
	f.resolves(t, otherDevice, thread, id(61), true, nil)
	kept, _ := tab.keeps(thread, "Plan")
	// Its page's own board is that one, and it takes changes there.
	own := f.boardTabOn(t, 5, kept)
	if joined := own.joinBoard("chat", id(52), "0"); joined.Items["a"] == nil {
		t.Fatal(joined)
	}
	own.draws("chat", 1, boxNamed("b"))
	own.sees()
}
