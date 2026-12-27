package boardowner

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

const (
	pageID = "10000000-0000-4000-8000-000000009999"
	start  = uint64(1_900_000_000_000)
)

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, false)) }

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func openSet(t testing.TB, root string) *Set {
	t.Helper()
	pagestore.FastForTests = true
	defer func() { pagestore.FastForTests = false }()
	key, err := pagestore.FindKeyFile(root, "space", func(string) string { return "" }, "/nonexistent")
	must(t, err)
	store, err := pagestore.OpenBoards(context.Background(), root, "space", key)
	must(t, err)
	return NewSet(store)
}

type tab struct {
	t      testing.TB
	board  *Board
	sub    *Sub
	number uint64
}

func (s *Set) tab(t testing.TB, writer string, from uint64) (*tab, Joined) {
	t.Helper()
	b, sub, j, err := s.Join(context.Background(), pageID, Chat, Sub{Device: "device-" + writer, Name: strings.ToUpper(writer), Writer: writer}, true, from)
	must(t, err)
	return &tab{t, b, sub, j.Last}, j
}

func (w *tab) do(ops string) error {
	var c colabschema.BoardChange
	must(w.t, decode([]byte(fmt.Sprintf(`{"number":%d,"ops":%s}`, w.number+1, ops)), &c))
	err := w.board.Change(context.Background(), w.sub, c, start)
	if err == nil {
		w.number++
	}
	return err
}

func (w *tab) hears(want string) {
	w.t.Helper()
	select {
	case e := <-w.sub.Out:
		raw, err := json.Marshal(e.Change)
		must(w.t, err)
		if !strings.Contains(string(raw), want) {
			w.t.Fatalf("heard %s, want %s", raw, want)
		}
	default:
		w.t.Fatal("heard nothing")
	}
}

func shows(t testing.TB, s *Set, want string) {
	t.Helper()
	items, _, err := s.View(context.Background(), pageID, Chat)
	must(t, err)
	raw, err := json.Marshal(items)
	must(t, err)
	if string(raw) != want {
		t.Fatalf("shows %s\nwant  %s", raw, want)
	}
}

const box = `{"id":"a","kind":"box","at":[0,0,10,10],"order":"a1"}`

func TestTwoPeopleOnOneBoardGetTheSameAndItIsThereAgain(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	set := openSet(t, root)
	ann, j := set.tab(t, "ann", 0)
	bob, _ := set.tab(t, "bob", 0)
	if len(j.Items) != 0 || !j.Known {
		t.Fatalf("%+v", j)
	}
	must(t, ann.do(`[{"id":"a","put":`+box+`}]`))
	ann.hears(`"by":"ANN"`)
	bob.hears(`"by":"ANN"`)
	must(t, ann.do(`[{"id":"a","set":{"at":[5,5,10,10]}}]`))
	must(t, bob.do(`[{"id":"a","set":{"color":"red"}}]`))
	both := `{"a":{"at":[5,5,10,10],"by":"ANN","color":"red","id":"a","kind":"box","order":"a1"}}`
	shows(t, set, both)
	must(t, set.Close())

	set = openSet(t, root)
	defer set.Close()
	shows(t, set, both)
	ann, j = set.tab(t, "ann", 2)
	if j.Items != nil || len(j.Missed) != 2 || j.Last != 2 {
		t.Fatalf("back with what was missed: %+v", j)
	}
	must(t, ann.do(`[{"id":"a","delete":true}]`))
	shows(t, set, `{}`)
	must(t, ann.do(`[{"id":"a","restore":true}]`))
	shows(t, set, both)
}

func TestARepeatIsStoredOnce(t *testing.T) {
	set := openSet(t, filepath.Join(t.TempDir(), "data"))
	defer set.Close()
	ann, _ := set.tab(t, "ann", 0)
	must(t, ann.do(`[{"id":"a","put":`+box+`}]`))
	ann.hears(`"revision":2`)
	ann, j := set.tab(t, "ann", 0)
	if j.Last != 1 {
		t.Fatal(j)
	}
	ann.number = 0 // it did not hear the answer
	must(t, ann.do(`[{"id":"a","put":`+box+`}]`))
	ann.hears(`"revision":2`)
	ann.number = 0
	if err := ann.do(`[{"id":"a","delete":true}]`); !errors.Is(err, ErrOther) {
		t.Fatal(err)
	}
}

func TestARefusedChangeLeavesNothing(t *testing.T) {
	set := openSet(t, filepath.Join(t.TempDir(), "data"))
	defer set.Close()
	ann, _ := set.tab(t, "ann", 0)
	if err := ann.do(`[{"id":"a","put":` + box + `},{"id":"b","put":{"id":"b"}}]`); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	pages, err := set.store.Pages(context.Background())
	must(t, err)
	if len(pages) != 0 {
		t.Fatal("a refused first change left a board")
	}
	must(t, ann.do(`[{"id":"a","put":`+box+`}]`)) // the number was still free
	watcher, err := func() (*tab, error) {
		b, sub, _, err := set.Join(context.Background(), pageID, Chat, Sub{Device: "x"}, false, 0)
		return &tab{t: t, board: b, sub: sub}, err
	}()
	must(t, err)
	if err := watcher.do(`[{"id":"a","delete":true}]`); !errors.Is(err, ErrDenied) {
		t.Fatal("who only reads has drawn:", err)
	}
}

func TestARemovedDeviceDrawsNoMore(t *testing.T) {
	set := openSet(t, filepath.Join(t.TempDir(), "data"))
	defer set.Close()
	ann, _ := set.tab(t, "ann", 0)
	must(t, ann.do(`[{"id":"a","put":`+box+`}]`))
	must(t, set.Remove(context.Background(), "device-ann"))
	if err := ann.do(`[{"id":"a","delete":true}]`); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
	// Even if its connection stood, the store refuses it.
	ann.board.subs[ann.sub] = true
	if err := ann.do(`[{"id":"a","delete":true}]`); !errors.Is(err, ErrDenied) {
		t.Fatal(err)
	}
}

func TestAPagesBoardsGoWithIt(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	set := openSet(t, root)
	defer set.Close()
	ctx := context.Background()
	ann, _ := set.tab(t, "ann", 0)
	must(t, ann.do(`[{"id":"a","put":{"id":"a","kind":"text","at":[0,0,1,1],"order":"a1","text":"UNIQUEWORD"}}]`))
	raw, err := os.ReadFile(filepath.Join(root, "colab", pagestore.BoardsName))
	must(t, err)
	if bytes.Contains(raw, []byte("UNIQUEWORD")) {
		t.Fatal("the file holds plain text")
	}
	must(t, set.Tend(ctx, time.UnixMilli(int64(start)), func() ([]string, error) { return []string{pageID}, nil }, func(_, _ string) bool { return false }))
	if items, _, _ := set.View(ctx, pageID, Chat); len(items) != 1 {
		t.Fatal("a page that stays lost its board")
	}
	must(t, set.Delete(ctx, pageID))
	if !ann.board.Ended(ann.sub) {
		t.Fatal("the tab was not told")
	}
	shows(t, set, `{}`)
}

func TestAFullBoardForgetsWhatWasDeletedFirst(t *testing.T) {
	set := openSet(t, filepath.Join(t.TempDir(), "data"))
	defer set.Close()
	ann, _ := set.tab(t, "ann", 0)
	many := func(prefix string, count int, what func(id string) string) string {
		var ops []string
		for n := range count {
			id := fmt.Sprintf("%s%d", prefix, n)
			ops = append(ops, fmt.Sprintf(`{"id":%q,%s}`, id, what(id)))
		}
		return "[" + strings.Join(ops, ",") + "]"
	}
	put := func(id string) string {
		return fmt.Sprintf(`"put":{"id":%q,"kind":"box","at":[0,0,1,1],"order":"a1"}`, id)
	}
	gone := func(string) string { return `"delete":true` }
	must(t, ann.do(many("a", 3000, put)))
	must(t, ann.do(many("a", 3000, gone)))
	must(t, ann.do(many("b", 3000, put)))
	if got := ann.board.page.Left.Blocks; got != 2000 {
		t.Fatalf("%d deleted things are kept", got)
	}
	var refused *colabschema.BlockRefused
	if err := ann.do(many("c", 2001, put)); !errors.As(err, &refused) || refused.Code != "COLAB_CAPACITY" {
		t.Fatal(err)
	}
	must(t, ann.do(many("c", 2000, put)))
}

func TestWhatGrowsIsShownAndNotStored(t *testing.T) {
	set := openSet(t, filepath.Join(t.TempDir(), "data"))
	defer set.Close()
	ann, _ := set.tab(t, "ann", 0)
	bob, _ := set.tab(t, "bob", 0)
	must(t, ann.board.Show(ann.sub, json.RawMessage(`{"line":[1,2]}`)))
	if e := <-bob.sub.Out; e.Live == nil || e.Live.Name != "ANN" || string(e.Live.Data) != `{"line":[1,2]}` {
		t.Fatalf("%+v", e)
	}
	ann.board.Leave(ann.sub)
	if e := <-bob.sub.Out; e.Live == nil || e.Live.Data != nil {
		t.Fatal("bob still sees ann's pointer")
	}
	shows(t, set, `{}`)
}

func TestTheTwoStoresShareAKeyThatIsNeverReplaced(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	set := openSet(t, root)
	ann, _ := set.tab(t, "ann", 0)
	must(t, ann.do(`[{"id":"a","put":`+box+`}]`))
	must(t, set.Close())
	key, err := pagestore.FindKeyFile(root, "space", func(string) string { return "" }, "/nonexistent")
	must(t, err)
	must(t, os.Rename(key.Path, key.Path+".away"))
	var missing *pagestore.KeyError
	if _, err = pagestore.Open(context.Background(), root, "space", key); !errors.As(err, &missing) {
		t.Fatal("pages.db made a new key beside boards that need the old one:", err)
	}
	must(t, os.Rename(key.Path+".away", key.Path))
	pages, err := pagestore.Open(context.Background(), root, "space", key)
	must(t, err)
	must(t, pages.Close())
	set = openSet(t, root)
	defer set.Close()
	if items, _, err := set.View(context.Background(), pageID, Chat); err != nil || len(items) != 1 {
		t.Fatal(err)
	}
}

func TestATabThatMissedNothingIsToldSo(t *testing.T) {
	set := openSet(t, filepath.Join(t.TempDir(), "data"))
	defer set.Close()
	ann, j := set.tab(t, "ann", 0)
	if !j.Whole {
		t.Fatal("a new tab gets the whole board")
	}
	must(t, ann.do(boxOps("a")))
	_, j = set.tab(t, "bob", ann.board.now.revision)
	raw, err := json.Marshal(j)
	must(t, err)
	if strings.Contains(string(raw), "items") || !strings.Contains(string(raw), `"whole":false`) {
		t.Fatal(string(raw)) // else the tab would take it for an empty board
	}
}

func TestABoardDrawnWhileTheCleaningReadsThePagesStays(t *testing.T) {
	set := openSet(t, filepath.Join(t.TempDir(), "data"))
	defer set.Close()
	ann, _ := set.tab(t, "ann", 0)
	must(t, set.Tend(context.Background(), time.UnixMilli(int64(start)), func() ([]string, error) {
		must(t, ann.do(boxOps("a"))) // on a page that is newer than this list
		return nil, nil
	}, func(_, _ string) bool { return false }))
	must(t, ann.do(boxOps("b")))
	if ids, err := set.Check(context.Background()); err != nil || len(ids) != 1 {
		t.Fatal(ids, err)
	}
}

func TestABoardWhoseFirstChangeWasCutOffTakesTheNext(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	set := openSet(t, root)
	ann, _ := set.tab(t, "ann", 0)
	// As a crash, or an error, right after the board was made.
	must(t, set.store.Create(context.Background(), ann.board.id, start, nil, nil))
	if ids, err := set.Check(context.Background()); err != nil || len(ids) != 0 {
		t.Fatal("a board that nobody drew on is named", ids, err)
	}
	must(t, ann.do(boxOps("a")))
	must(t, set.Close())
	set = openSet(t, root)
	defer set.Close()
	if _, j := set.tab(t, "bob", 0); len(j.Items) != 1 {
		t.Fatal(j)
	}
}

func boxOps(id string) string {
	return fmt.Sprintf(`[{"id":%q,"put":{"id":%q,"kind":"box","at":[0,0,9,9],"order":"a1"}}]`, id, id)
}
