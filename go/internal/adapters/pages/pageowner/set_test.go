package pageowner

import (
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// follower is a set that follows a page, with what it reported.
type follower struct {
	*Set
	t       *testing.T
	at      time.Time
	reports []string
	keyPath string
}

func newFollower(t *testing.T) *follower {
	t.Helper()
	pagestore.FastForTests = true
	defer func() { pagestore.FastForTests = false }()
	f := &follower{t: t, at: time.UnixMilli(int64(start))}
	local := openStore(t, t.TempDir()+"/data")
	f.keyPath = local.KeyPath()
	f.Set = NewSet(local, alone{}, nil, func(err error) { f.reports = append(f.reports, err.Error()) })
	return f
}

func (f *follower) follow(content object) object {
	return f.Follow(f.t.Context(), pageID, Content{Page: content, Newest: func() (bool, error) { return true, nil }}, f.at)
}

func content(blocks object) object {
	return object{"html": "", "meta": object{"title": "Page", "pageType": "blocks"}, "blocks": blocks}
}

func sameJSON(t *testing.T, a, b any) bool {
	t.Helper()
	x, err := json.Marshal(a)
	must(t, err)
	y, err := json.Marshal(b)
	must(t, err)
	return string(x) == string(y)
}

func TestImportRereadsWithoutDuplicatingVersionsOrFallingBack(t *testing.T) {
	root := filepath.Join(t.TempDir(), "data")
	f := &follower{Set: NewSet(openStore(t, root), alone{}, nil, func(err error) { t.Error(err) }), t: t, at: time.UnixMilli(int64(start))}
	blocks := fourBlocks()
	f.follow(content(blocks))
	blocks[blockID(1)] = paragraph("b", "Edited.")
	want := Content{Page: content(blocks), Revision: "edited"}
	var first uint64
	for attempt := range 2 {
		got, versions, err := f.Import(t.Context(), pageID, want, f.at)
		must(t, err)
		if !sameJSON(t, got, want.Page) || versions != 1 || len(f.pages) != 0 {
			t.Fatalf("attempt %d: %d earlier texts, %d pages resident, got %v", attempt, versions, len(f.pages), got)
		}
		saved, err := f.store.Load(t.Context(), pageID)
		must(t, err)
		if attempt == 0 {
			first = saved.Revision
		} else if first != saved.Revision {
			t.Fatal("retry made a second change")
		}
	}
	f.Admit(func(string) bool { return false }, nil)
	if _, _, err := f.Import(t.Context(), blockID(99), want, f.at); !errors.Is(err, ErrDiffers) {
		t.Fatalf("input accepted without a stored page: %v", err)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "colab", pagestore.DatabaseName)+"?mode=rw")
	must(t, err)
	defer db.Close()
	_, err = db.ExecContext(t.Context(), "UPDATE versions SET value=zeroblob(32)")
	must(t, err)
	if _, _, err := f.Import(t.Context(), pageID, want, f.at); err == nil {
		t.Fatal("accepted a damaged earlier text")
	}
}

func TestTheSetFollowsAPage(t *testing.T) {
	f := newFollower(t)
	blocks := fourBlocks()
	check := func() {
		t.Helper()
		if got := f.follow(content(maps.Clone(blocks))); !sameJSON(t, got, content(blocks)) || len(f.reports) > 0 {
			t.Fatal(f.reports)
		}
	}
	check()
	p := f.pages[pageID]
	_, first := p.View()
	check()
	if _, again := p.View(); again != first {
		t.Fatal("a read without a change stored one")
	}
	blocks[blockID(1)] = paragraph("b", "Edited.")
	blocks[blockID(2)] = paragraph("c", "Start.")
	blocks[blockID(2)].(object)["deleted"] = json.Number(num(start))
	blocks[blockID(7)] = paragraph("g", "New.")
	check()
	view, _ := p.View()
	if view.Blocks[blockID(2)] != nil || p.page.Left.Blocks != 1 {
		t.Fatal("the deleted block is still on the page")
	}
	if list, err := f.store.Versions(t.Context(), p.page, blockID(1), start); err != nil || len(list) != 1 || !strings.Contains(string(list[0].Value), "Start.") {
		t.Fatal("the replaced text was not kept", list, err)
	}
	// Past its time the block is gone here, and space.db still has it.
	f.at = f.at.Add(8 * 24 * time.Hour)
	check()
	f.Tend(t.Context(), f.at, func() ([]string, error) { return []string{pageID}, nil })
	check()
	if f.pages[pageID] != nil && f.pages[pageID].page.Left.Blocks != 0 {
		t.Fatal("the trash was not emptied")
	}
	delete(blocks, blockID(2)) // space.db removes it later
	check()
	// A crowded page loses deleted blocks before their time, as today.
	blocks[blockID(1)].(object)["deleted"] = json.Number(num(uint64(f.at.UnixMilli())))
	check()
	delete(blocks, blockID(1))
	check()
	if n := f.pages[pageID].page.Left.Blocks; n != 0 {
		t.Fatal("blocks left in the trash", n)
	}
}

func TestAPageThatIsNoLongerOneOfBlocksLeaves(t *testing.T) {
	for name, gone := range map[string]func(*follower){
		"reverted": func(f *follower) {
			f.follow(object{"html": "<p>", "meta": object{"title": "Page"}})
		},
		"deleted": func(f *follower) { f.Delete(t.Context(), pageID) },
		"missing in space.db": func(f *follower) {
			f.Tend(t.Context(), f.at, func() ([]string, error) { return nil, nil })
		},
	} {
		f := newFollower(t)
		f.follow(content(fourBlocks()))
		gone(f)
		if pages, err := f.store.Pages(t.Context()); err != nil || len(pages) > 0 || len(f.reports) > 0 || len(f.pages) > 0 {
			t.Errorf("%s: %v %v %v", name, pages, err, f.reports)
		}
		f.follow(content(fourBlocks())) // and it can come again
		if len(f.reports) > 0 || f.pages[pageID] == nil {
			t.Errorf("%s: %v", name, f.reports)
		}
	}
}

// A page that differs is answered from space.db from then on, and said so once.
func TestADifferenceStopsThePage(t *testing.T) {
	f := newFollower(t)
	f.follow(content(fourBlocks()))
	// Its stored row and its owner no longer agree.
	p := f.pages[pageID]
	next := maps.Clone(p.now.Blocks)
	next[blockID(0)] = paragraph("a", "Another.")
	p.now.Blocks = next
	want := content(maps.Clone(next))
	for range 3 {
		if got := f.follow(want); !reflect.DeepEqual(got, want) {
			t.Fatal("the answer is not the one of space.db")
		}
	}
	if len(f.reports) != 1 || !strings.Contains(f.reports[0], pageID) || strings.Contains(f.reports[0], "Another") {
		t.Fatal(f.reports)
	}
}

// A read that is older than what was followed must not bring it back.
func TestAnOldReadIsNotFollowed(t *testing.T) {
	f := newFollower(t)
	f.follow(content(fourBlocks()))
	_, before := f.pages[pageID].View()
	old := content(object{blockID(0): paragraph("a", "Old.")})
	for _, current := range []func() (bool, error){
		func() (bool, error) { return false, nil },
		func() (bool, error) { return false, errors.New("closed") },
	} {
		if got := f.Follow(t.Context(), pageID, Content{Page: old, Newest: current}, f.at); !reflect.DeepEqual(got, old) {
			t.Fatal("another answer")
		}
	}
	if _, after := f.pages[pageID].View(); after != before || len(f.reports) > 0 {
		t.Fatal("an old read was stored", f.reports)
	}
}

// A page that is busy with a change holds up nobody else's page.
func TestOtherPagesOpenWhileOneIsBusy(t *testing.T) {
	f := newFollower(t)
	f.follow(content(fourBlocks()))
	busy, err := f.Open(t.Context(), pageID, f.at)
	must(t, err)
	busy.mu.Lock()
	due := make(chan struct{})
	go func() { defer close(due); f.Due(f.at, 0, 0) }()
	defer func() { busy.mu.Unlock(); <-due }()
	// Due may be anywhere on its way to the busy page.
	for range 50 {
		opened := make(chan struct{})
		go func() { defer close(opened); _, _ = f.Open(t.Context(), pageID, f.at) }()
		select {
		case <-opened:
		case <-time.After(10 * time.Second):
			t.Fatal("a page does not open while another one is busy")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestUnusedPagesAreClosed(t *testing.T) {
	f := newFollower(t)
	f.follow(content(fourBlocks()))
	live := func() ([]string, error) { return []string{pageID}, nil }
	f.Tend(t.Context(), f.at.Add(closeAfter), live)
	if f.pages[pageID] == nil {
		t.Fatal("closed too early")
	}
	f.Tend(t.Context(), f.at.Add(closeAfter+time.Second), live)
	if f.pages[pageID] != nil {
		t.Fatal("still open")
	}
	must(t, f.Close())
	if _, err := os.Stat(f.keyPath); err != nil {
		t.Fatal(err)
	}
}

// A page with everything the rules know goes in and out as it was.
func TestTheSetKeepsEveryKindOfBlock(t *testing.T) {
	raw, err := os.ReadFile("../../../../../extensions/tmt-colab/contracts/vectors/blocks-v1.json")
	must(t, err)
	var corpus struct {
		Valid []struct {
			Name   string
			Blocks object
		}
	}
	must(t, decode(raw, &corpus))
	f := newFollower(t)
	f.at = time.UnixMilli(1) // before any of their times
	for _, c := range corpus.Valid {
		if colabschema.ValidateBlocks(c.Blocks) != nil {
			t.Fatal(c.Name)
		}
		if got := f.follow(content(c.Blocks)); !sameJSON(t, got, content(c.Blocks)) || len(f.reports) > 0 {
			t.Fatal(c.Name, f.reports)
		}
	}
	if len(corpus.Valid) < 5 {
		t.Fatal("too few pages")
	}
}
