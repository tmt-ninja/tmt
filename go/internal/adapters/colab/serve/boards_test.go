package serve

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// boardTab opens a tab that knows whiteboards.
func (f *fixture) boardTab(t *testing.T, n int) *openTab {
	t.Helper()
	return f.boardTabOn(t, n, id(1))
}

func (f *fixture) boardTabOn(t *testing.T, n int, page string) *openTab {
	t.Helper()
	tab := f.openTabOn(t, f.dial(t, n, boardProtocol), id(n), page)
	tab.c.SetReadLimit(frameLimit) // as a browser, which has none
	tab.next("board-ready")
	return tab
}

func (tab *openTab) joinBoard(board, writer string, from string) (out struct {
	Board    string
	Revision uint64
	Last     uint64
	Known    bool
	Items    map[string]map[string]any
	Missed   []any
}) {
	tab.t.Helper()
	tab.put("board-join", object{"board": board, "writer": writer, "fresh": true, "from": from})
	tab.whole("board-joined", &out)
	return out
}

func (tab *openTab) draws(board string, number int, op object) {
	tab.t.Helper()
	tab.put("board-change", object{"board": board, "change": object{"number": number, "ops": []any{op}}})
}

func (tab *openTab) sees() (out struct {
	Board  string
	Change struct {
		Revision, Number uint64
		Writer           string
		Ops              []object
	}
}) {
	tab.t.Helper()
	tab.whole("board-changed", &out)
	return out
}

func boxNamed(name string) object {
	return object{"id": name, "put": object{"id": name, "kind": "box", "at": []int{0, 0, 10, 10}, "order": "a1", "text": "Order"}}
}

func boardFixture(t *testing.T) *fixture {
	t.Helper()
	f := start(t)
	f.register(t, 4)
	f.create(t)
	return f
}

func TestTwoTabsDrawOnOneBoardAndTheServeComesBackWithIt(t *testing.T) {
	f := boardFixture(t)
	f.register(t, 5)
	ann, bob := f.boardTab(t, 4), f.boardTab(t, 5)
	if got := ann.joinBoard("chat", id(41), "0"); !got.Known || len(got.Items) != 0 {
		t.Fatalf("%+v", got)
	}
	bob.joinBoard("chat", id(51), "0")
	ann.draws("chat", 1, boxNamed("a"))
	for _, tab := range []*openTab{ann, bob} {
		if got := tab.sees(); got.Change.Number != 1 || got.Change.Writer != id(41) || len(got.Change.Ops) != 1 {
			t.Fatalf("%+v", got)
		}
	}
	bob.put("board-live", object{"board": "chat", "live": object{"at": []int{3, 4}}})
	if got := ann.next("board-live"); got["live"].(object)["writer"] != id(51) {
		t.Fatal(got)
	}
	bob.draws("chat", 1, object{"id": "a", "set": object{"at": []float64{0.5, 0, 1, 1}}})
	if got := bob.next("board-refused"); got["code"] != "COLAB_INVALID" || got["number"] != "1" {
		t.Fatal(got)
	}
	bob.draws("chat", 1, object{"id": "a", "set": object{"color": "red"}}) // the number was still free
	ann.sees()
	bob.sees()
	// Another conversation has a board of its own.
	f.startThread(t, otherDevice, id(77))
	if got := bob.joinBoard(id(77), id(52), "0"); len(got.Items) != 0 {
		t.Fatalf("%+v", got)
	}

	f.halt(t)
	f = serveAt(t, f.root, f.exe, "")
	ann = f.boardTab(t, 4)
	got := ann.joinBoard("chat", id(41), "0")
	if got.Last != 1 || got.Items["a"]["color"] != "red" || got.Items["a"]["text"] != "Order" {
		t.Fatalf("after a restart: %+v", got)
	}
}

func TestATabFromBeforeHearsNothingOfBoards(t *testing.T) {
	f := boardFixture(t)
	tab := f.openTab(t, f.dial(t, 4, pageStoreProtocol), id(4))
	for {
		var kind string
		raw := object{}
		must(t, strict(tab.read(), &raw))
		if kind, _ = raw["type"].(string); kind == "board-ready" {
			t.Fatal("an older tab ends its connection on a message that it does not know")
		}
		if kind == "page-ready" { // comes after it
			break
		}
	}
	if _, err := os.Lstat(filepath.Join(f.root, "colab", pagestore.BoardsName)); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("boards.db is there before anybody opened a board:", err)
	}
}

func TestADeletedPageTakesItsBoardsAlong(t *testing.T) {
	f := boardFixture(t)
	tab := f.boardTab(t, 4)
	tab.joinBoard("chat", id(41), "0")
	tab.draws("chat", 1, boxNamed("a"))
	tab.sees()
	f.manage(t, "page.delete", object{"pageId": id(1)})
	if left, err := f.boards.set.Check(t.Context()); err != nil || len(left) != 0 {
		t.Fatal(left, err)
	}
}

func TestABackupHoldsAndNamesTheBoards(t *testing.T) {
	f := boardFixture(t)
	tab := f.boardTab(t, 4)
	tab.joinBoard("chat", id(41), "0")
	tab.draws("chat", 1, boxNamed("a"))
	tab.sees()
	to := filepath.Join(t.TempDir(), "backup")
	report, err := backupOf(t, f.root, to)
	must(t, err)
	if !slices.Equal(report.Boards, []string{id(1) + "/chat"}) || report.KeyFile == "" {
		t.Fatalf("%+v", report)
	}
	// What the check read is a copy: the board is in the folder itself.
	if info, err := os.Lstat(filepath.Join(to, "colab", pagestore.BoardsName)); err != nil || info.Size() == 0 {
		t.Fatal(info, err)
	}
	exists := func(root string) bool {
		_, err := os.Lstat(filepath.Join(root, "colab", pagestore.DatabaseName))
		return err == nil
	}
	if exists(to) != exists(f.root) {
		t.Fatal("the backup has another set of files than the space")
	}
}

// startThread makes a thread of a device.
func (f *fixture) startThread(t *testing.T, w page.Writer, thread string) {
	f.thread(t, w, thread, 1, false)
}

func (f *fixture) thread(t *testing.T, w page.Writer, thread string, revision int, deleted bool) {
	t.Helper()
	var value object
	must(t, json.Unmarshal(wire(t, object{"version": 1, "kind": "thread", "spaceId": f.Space(), "pageId": id(1), "epoch": "1", "senderDevice": w.ID,
		"revision": fmt.Sprint(revision), "deleted": deleted, "deviceName": "Laptop", "at": "1000", "threadId": thread, "anchor": nil, "resolved": false}), &value))
	f.commitPage(t, func(v *page.View) (*page.Publication, error) {
		return f.owner.PrepareOwn(t.Context(), v, w, colabmodel.NewGeneratedID(), []page.Record{{Root: "threads", Key: fmt.Sprint(thread, ":", revision), Value: value}})
	})
}

func (f *fixture) resolves(t *testing.T, w page.Writer, thread, action string, resolved bool, previous any) {
	t.Helper()
	record := object{"version": 1, "kind": "thread-status", "spaceId": f.Space(), "pageId": id(1), "epoch": "1", "senderDevice": w.ID,
		"revision": "1", "deleted": false, "deviceName": "Laptop", "at": "3", "actionId": action, "thread": object{"writer": w.ID, "id": thread},
		"previous": previous, "resolved": resolved, "actor": "person", "agentName": nil, "recipients": []any{}}
	var value object
	must(t, json.Unmarshal(wire(t, record), &value))
	f.commitPage(t, func(v *page.View) (*page.Publication, error) {
		return f.owner.PrepareOwn(t.Context(), v, w, colabmodel.NewGeneratedID(), []page.Record{{Root: "messages", Key: action + ":thread-status", Value: value}})
	})
}

func TestABoardOfAResolvedThreadIsSeenAndNotDrawnOn(t *testing.T) {
	f := boardFixture(t)
	tab, thread := f.boardTab(t, 4), id(77)
	refused := func(want string) {
		t.Helper()
		if got := tab.next("board-refused"); got["code"] != want {
			t.Fatal(got)
		}
	}
	tab.put("board-join", object{"board": thread, "writer": id(41), "fresh": true, "from": "0"})
	refused("COLAB_THREAD_GONE")
	f.comment(t, otherDevice, 60) // in Chat, which has no second name
	tab.put("board-join", object{"board": otherDevice.ID, "writer": id(41), "fresh": true, "from": "0"})
	refused("COLAB_THREAD_GONE")
	f.startThread(t, otherDevice, thread)
	tab.joinBoard(thread, id(41), "0")
	tab.draws(thread, 1, boxNamed("a"))
	tab.sees()

	f.resolves(t, otherDevice, thread, id(61), true, nil)
	tab.draws(thread, 2, boxNamed("b"))
	refused("COLAB_THREAD_RESOLVED")
	if got := tab.joinBoard(thread, id(41), "0"); len(got.Items) != 1 || got.Last != 1 {
		t.Fatalf("a resolved thread's board is not seen: %+v", got)
	}
	f.resolves(t, otherDevice, thread, id(63), false, object{"writer": otherDevice.ID, "id": id(61)})
	tab.draws(thread, 2, boxNamed("b"))
	tab.sees()

	f.manage(t, "page.archive", object{"pageId": id(1)})
	tab = f.boardTab(t, 4)
	if got := tab.joinBoard(thread, id(41), "0"); len(got.Items) != 2 {
		t.Fatalf("an archived page's board is not seen: %+v", got)
	}
	tab.draws(thread, 3, boxNamed("c"))
	refused("COLAB_PAGE_ARCHIVED")
}

func TestADeletedThreadsBoardGoesAfterSevenDays(t *testing.T) {
	f := boardFixture(t)
	tab, thread := f.boardTab(t, 4), id(77)
	f.startThread(t, otherDevice, thread)
	tab.joinBoard(thread, id(41), "0")
	tab.draws(thread, 1, boxNamed("a"))
	tab.sees()
	f.thread(t, otherDevice, thread, 2, true)
	tab.draws(thread, 2, boxNamed("b"))
	if got := tab.next("board-refused"); got["code"] != "COLAB_THREAD_GONE" {
		t.Fatal(got)
	}
	left := func(now uint64) int {
		t.Helper()
		// Each time as in another hour.
		set, err := f.openBoards(t.Context())
		must(t, err)
		f.tendBoards(t.Context(), time.UnixMilli(int64(now)))
		boards, err := set.Check(t.Context())
		must(t, err)
		return len(boards)
	}
	const deleted = 1000
	if n := left(deleted + colabpage.KeptFor - 1); n != 1 {
		t.Fatal("it went before its time")
	}
	if n := left(deleted + 2*colabpage.KeptFor); n != 0 {
		t.Fatal("it is still there")
	}
}
