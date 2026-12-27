package serve

import (
	"database/sql"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

func (f *fixture) counted(t *testing.T) FileCounts {
	t.Helper()
	report, err := ReadStoredFiles(t.Context(), f.root, f.exe)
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
	f.wantFiles(t, 1, 0, 2)
}

func TestAPageThatIsNotReadInFullHasNoCount(t *testing.T) {
	f, attach := withFiles(t)
	attach("one.txt", []byte("one"))
	named, err := f.owner.NamedFiles(t.Context(), id(1))
	must(t, err)
	if len(named.InUse) != 1 {
		t.Fatal(named)
	}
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
