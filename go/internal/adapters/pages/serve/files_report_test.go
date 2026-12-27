package serve

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/extobjects"
	"github.com/tmt-ninja/tmt/go/internal/extstate"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

func (f *fixture) counted(t *testing.T) FileCounts {
	t.Helper()
	report, err := ReadStoredFiles(t.Context(), f.root)
	must(t, err)
	if len(report.Pages) != 1 || report.Pages[0].Page != id(1) {
		t.Fatalf("%+v", report)
	}
	return report.Pages[0]
}

func (f *fixture) wantFiles(t *testing.T, inUse, takenOff, unused uint64) {
	t.Helper()
	got := f.counted(t)
	if got.Counts == nil {
		t.Fatal("not checked: ", *got.NotChecked)
	}
	if got.Title == nil || *got.Title != "Plan" {
		t.Fatal("the count does not name its page")
	}
	n := *got.Counts
	if n.InUse != inUse || n.TakenOff != takenOff || n.Unused != unused || n.Stored != inUse+takenOff+unused || n.StoredBytes < n.InUseBytes || inUse > 0 && n.InUseBytes == 0 {
		t.Fatalf("%+v, want %d in use, %d taken off, %d unused", n, inUse, takenOff, unused)
	}
}

func (f *fixture) wantNotChecked(t *testing.T, reason string) {
	t.Helper()
	if got := f.counted(t); got.Counts != nil || got.NotChecked == nil || *got.NotChecked != reason {
		t.Fatalf("%+v, want %s", got, reason)
	}
}

func (f *fixture) takeOff(t *testing.T, file string) {
	t.Helper()
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	cut, err := v.NativeAttachment(f.local.ID)
	must(t, err)
	must(t, nativePage{f.Server}.PublishList(t.Context(), id(1), cut.Base, cut.Source, pagemodel.DocumentAttachmentChange{Remove: []string{file}}))
}

func TestStoredFilesAreCountedByWhatNamesThem(t *testing.T) {
	f, attach := withFiles(t)
	f.wantFiles(t, 0, 0, 0)
	attach("one.txt", []byte("one"))
	second := attach("two.txt", []byte("two"))
	f.wantFiles(t, 2, 0, 0)
	f.takeOff(t, second)
	f.wantFiles(t, 1, 1, 0)

	slots, err := f.slots()
	must(t, err)
	_, err = slots.Stage(id(1), "three.txt", "", []byte("three"), uint64(time.Now().UnixMilli()))
	must(t, err)
	f.wantNotChecked(t, "changing")
}

// The new key's copy is in use. The old copy, and a file that had left the list
// before, are named by nothing that a reader can open.
func TestAFilesOldCopyIsUnusedAfterANewKey(t *testing.T) {
	f, attach := withFiles(t)
	attach("one.txt", []byte("one"))
	f.takeOff(t, attach("two.txt", []byte("two")))
	f.rekeyed(t)
	// The list has the new copy a moment before the serve is done with it.
	settle(func() FileCounts { return f.counted(t) }, func(got FileCounts) bool { return got.Counts != nil })
	f.wantFiles(t, 1, 0, 2)
}

func TestAPageThatIsNotReadInFullHasNoCount(t *testing.T) {
	f, attach := withFiles(t)
	attach("one.txt", []byte("one"))
	f.rekeyed(t)
	db, err := sql.Open("sqlite", filepath.Join(f.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
	must(t, err)
	defer db.Close()
	gone, err := db.Exec("DELETE FROM epoch_secrets WHERE epoch='00000000000000000001'")
	must(t, err)
	if n, _ := gone.RowsAffected(); n != 1 {
		t.Fatal(n)
	}
	f.wantNotChecked(t, "unreadable")
}

// One page that cannot be read costs its own count and no other.
func TestAnUnreadablePageLeavesTheOthersCounted(t *testing.T) {
	f, attach := withFiles(t)
	attach("one.txt", []byte("one"))
	must(t, f.owner.Create(t.Context(), id(5), f.local, object{"html": "", "meta": object{"title": "Broken", "pageType": "blocks"}, "blocks": object{}}))
	db, err := sql.Open("sqlite", filepath.Join(f.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
	must(t, err)
	defer db.Close()
	_, err = db.Exec("DELETE FROM epoch_secrets WHERE page=?", id(5))
	must(t, err)
	report, err := ReadStoredFiles(t.Context(), f.root)
	must(t, err)
	if len(report.Pages) != 2 {
		t.Fatalf("%+v", report)
	}
	for _, p := range report.Pages {
		if p.Page == id(1) && (p.Counts == nil || p.Counts.InUse != 1) || p.Page == id(5) && (p.NotChecked == nil || *p.NotChecked != "unreadable") {
			t.Fatalf("%+v", p)
		}
	}
}

// Text that only the page store has stays there, with its history.
func TestCountingFilesWritesNothing(t *testing.T) {
	f, attach := withFiles(t)
	attach("one.txt", []byte("one"))
	tab := f.openTab(t, f.dial(t, 4), id(4))
	tab.join(pagemodel.NewGeneratedID(), true)
	state := func() string {
		waiting, err := f.owner.Store.Unwritten(t.Context())
		must(t, err)
		v, err := f.owner.Stored(t.Context(), id(1))
		must(t, err)
		return strings.Join(append(waiting, v.Revision), " ")
	}
	for range 5 {
		typed := time.Now()
		tab.send(typing("Typed. "))
		tab.changed()
		before := state()
		f.wantFiles(t, 1, 0, 0)
		after := state()
		if time.Since(typed) >= writeBackIdle {
			continue // the serve may have written it back in its own turn
		}
		if !strings.HasPrefix(before, id(1)+" ") || after != before {
			t.Fatal(before, after)
		}
		return
	}
	t.Fatal("no count was done before the serve's own turn to write back")
}

// A space where no file was ever attached here gets no folder for it.
func TestCountingFilesMakesNoFolder(t *testing.T) {
	f, _ := withFiles(t)
	f.wantFiles(t, 0, 0, 0)
	if _, err := os.Lstat(filepath.Join(f.root, "colab", "attach-slots")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

// heldPage stops an attach where the file is stored and no page names it.
type heldPage struct {
	nativePage
	stored, goOn chan struct{}
}

func (p heldPage) PublishList(ctx context.Context, id, base string, source [32]byte, change pagemodel.DocumentAttachmentChange) error {
	close(p.stored)
	<-p.goOn
	return p.nativePage.PublishList(ctx, id, base, source, change)
}

func TestAFileThatArrivesDuringTheCountIsNotCalledUnused(t *testing.T) {
	for name, test := range map[string]struct{ earlier, held bool }{
		"stored before the count, named during it": {earlier: true},
		"stored and named during the count":        {},
		"stored before the count, named after it":  {earlier: true, held: true},
		"stored during the count, named after it":  {held: true},
	} {
		t.Run(name, func(t *testing.T) {
			f, _ := withFiles(t)
			ctx := t.Context()
			client, _ := f.objects.Current()
			page := heldPage{nativePage{f.Server}, make(chan struct{}), make(chan struct{})}
			attached := make(chan error, 1)
			store := func() {
				data := []byte("one")
				slots, err := f.slots()
				must(t, err)
				slot, err := slots.Stage(id(1), "one.txt", "", data, uint64(time.Now().UnixMilli()))
				must(t, err)
				digest := sha256.Sum256(data)
				go func() { _, err := slots.Attach(ctx, slot, &digest, page, client); attached <- err }()
				select {
				case <-page.stored:
				case err := <-attached:
					t.Fatal("the attach ended early: ", err)
				}
			}
			name := func() {
				close(page.goOn)
				must(t, <-attached)
			}
			if test.earlier {
				store()
			}
			asked := 0
			count, reason := f.countStored(ctx, f.owner, &FileCounts{Page: id(1)}, func() (extobjects.Usage, error) {
				asked++
				if asked == 1 && !test.earlier {
					store()
				}
				if asked == 2 && !test.held { // the page was read before
					name()
				}
				return client.Usage(ctx, id(1), f.deletedPolicy)
			})
			if asked != 2 || count != nil || reason != "changing" {
				t.Fatalf("%d %+v %q", asked, count, reason)
			}
			if test.held {
				name()
			}
			f.wantFiles(t, 1, 0, 0)
		})
	}
}

// steppedPage stops an attach before each of its two writes to the page.
type steppedPage struct {
	nativePage
	at   chan string
	goOn chan struct{}
}

func (p steppedPage) PublishProof(ctx context.Context, base string, proofs ...pagemodel.AttachmentPublication) error {
	p.at <- "record"
	<-p.goOn
	return p.nativePage.PublishProof(ctx, base, proofs...)
}

func (p steppedPage) PublishList(ctx context.Context, id, base string, source [32]byte, change pagemodel.DocumentAttachmentChange) error {
	p.at <- "list"
	<-p.goOn
	return p.nativePage.PublishList(ctx, id, base, source, change)
}

// A browser stores a file, publishes its record and then lists it. The serve does
// not know of that attach, as here with a folder of its own: until the record the
// file counts as unused, and until the list as taken off. The contract says so.
func TestWhereAFileCountsWhileABrowserAddsIt(t *testing.T) {
	f, _ := withFiles(t)
	ctx := t.Context()
	client, _ := f.objects.Current()
	layout, err := extstate.OpenLayout(t.TempDir(), "colab", nil)
	must(t, err)
	slots, err := objectchannel.OpenSlots(layout)
	must(t, err)
	data := []byte("one")
	slot, err := slots.Stage(id(1), "one.txt", "", data, uint64(time.Now().UnixMilli()))
	must(t, err)
	digest := sha256.Sum256(data)
	page := steppedPage{nativePage{f.Server}, make(chan string), make(chan struct{})}
	attached := make(chan error, 1)
	go func() { _, err := slots.Attach(ctx, slot, &digest, page, client); attached <- err }()
	reaches := func(step string) {
		t.Helper()
		select {
		case at := <-page.at:
			if at != step {
				t.Fatal(at)
			}
		case err := <-attached:
			t.Fatal("the attach ended early: ", err)
		}
	}
	reaches("record")
	f.wantFiles(t, 0, 0, 1)
	page.goOn <- struct{}{}
	reaches("list")
	f.wantFiles(t, 0, 1, 0)
	page.goOn <- struct{}{}
	must(t, <-attached)
	f.wantFiles(t, 1, 0, 0)
}

func TestAPageWithNothingStoredIsCheckedToo(t *testing.T) {
	f, _ := withFiles(t)
	slots, err := f.slots()
	must(t, err)
	slot, err := slots.Stage(id(1), "first.txt", "", []byte("first"), uint64(time.Now().UnixMilli()))
	must(t, err)
	f.wantNotChecked(t, "changing")
	client, _ := f.objects.Current()
	digest := sha256.Sum256([]byte("first"))
	_, err = slots.Attach(t.Context(), slot, &digest, nativePage{f.Server}, client)
	must(t, err)
	if count, reason := f.countStored(t.Context(), f.owner, &FileCounts{Page: id(1)}, func() (extobjects.Usage, error) { return extobjects.Usage{}, nil }); count != nil || reason != "files-missing" {
		t.Fatalf("%+v %q", count, reason)
	}
}

func (f *fixture) rekeyed(t *testing.T) {
	t.Helper()
	ctx := t.Context()
	f.register(t, 2)
	f.request(t, "POST", "/.tmt/remote/device-events", wire(t, object{"type": "device.revoked", "deviceId": id(2), "grantRevision": 2}), http.Header{"Tmt-Device-Event": {"1"}}, 200)
	changed, err := f.owner.FreshKey(ctx, id(1))
	must(t, err)
	if !changed {
		t.Fatal("no new key")
	}
	moved := settle(func() bool {
		v, err := f.attachmentView(ctx, id(1))
		must(t, err)
		cut, err := v.NativeAttachment(f.local.ID)
		must(t, err)
		return cut.Epoch == "2" && len(cut.Listed) == 1 && cut.Listed[0].Epoch == "2"
	}, func(done bool) bool { return done })
	if !moved {
		t.Fatal("the file has no copy under the new key")
	}
}
