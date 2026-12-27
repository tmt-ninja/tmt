package serve

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func TestRootLocalAttachStagesUnderTheServeAndListsNothingWithoutTheObjectPeer(t *testing.T) {
	f := start(t)
	f.create(t)
	before, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	file := []byte("release notes")
	post := func(path string, body object) (int, []byte) {
		t.Helper()
		code, raw, err := Post(t.Context(), f.root, path, wire(t, body))
		must(t, err)
		return code, raw
	}
	code, raw := post(AttachStagePath, object{"version": 1, "page": id(1), "filename": "notes.txt", "source": encode(file)})
	var staged Staged
	if code != 200 || json.Unmarshal(raw, &staged) != nil || len(staged.Slot) != 32 {
		t.Fatalf("stage %d %s", code, raw)
	}
	if code, _ = post(AttachStagePath, object{"version": 1, "page": id(2), "filename": "notes.txt", "source": encode(file)}); code == 200 {
		t.Fatal("staged for a page that does not exist")
	}
	digest := sha256.Sum256(file)
	// Without Remote's object peer nothing uploads, so nothing is proven or listed.
	if code, raw = post(AttachPath, object{"version": 1, "page": id(1), "slot": staged.Slot, "sha256": hex.EncodeToString(digest[:])}); code == 200 {
		t.Fatalf("attached without an object peer: %s", raw)
	}
	after, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	if after.Revision != before.Revision {
		t.Fatal("a failed attach changed the page")
	}
	pending := func() map[string]any {
		t.Helper()
		code, raw := post(AttachPendingPath, object{"version": 1})
		var v map[string]any
		if code != 200 || json.Unmarshal(raw, &v) != nil {
			t.Fatalf("pending %d %s", code, raw)
		}
		return v
	}
	// The copy was sealed before the upload failed, so the slot resumes later.
	if got := pending(); len(got["slots"].([]any)) != 1 || got["counts"].(map[string]any)["sealed"] != float64(1) {
		t.Fatal("the sealed slot is not listed", got)
	}
	// A sealed transfer cannot be released without the object peer; the slot stays.
	if code, _ = post(AttachCancelPath, object{"version": 1, "slot": staged.Slot}); code == 200 {
		t.Fatal("cancelled a sealed slot without the object peer")
	}
	if got := pending(); len(got["slots"].([]any)) != 1 {
		t.Fatal("a refused cancel dropped the slot", got)
	}
	if code, raw = post(AttachCancelPath, object{"version": 1, "slot": strings.Repeat("a", 32)}); code != 200 || !strings.Contains(string(raw), `"absent"`) {
		t.Fatalf("absent slot %d %s", code, raw)
	}
	native := nativePage{f.Server}
	cut, err := native.Capture(t.Context(), id(1))
	must(t, err)
	w := cut.Writer
	if w.Context.Kind != "asset" || w.Context.AuthorDevice != f.local.ID || w.Context.Epoch != "1" || w.Revision != after.Revision || w.SourceDigest != sha256.Sum256([]byte("first")) || len(cut.Listed) != 0 {
		t.Fatalf("%+v", cut)
	}
	err = native.PublishList(t.Context(), id(1), "stale", w.SourceDigest, colabmodel.DocumentAttachmentChange{})
	if !errors.Is(err, objectchannel.ErrStale) {
		t.Fatal("stale list write", err)
	}
}

// The base a file was sealed for is gone, so the caller gets the stable code
// and nothing is left to resume.
func TestAnAttachToAPageThatMovedIsStaleAndKeepsNoSlot(t *testing.T) {
	f := start(t)
	f.create(t)
	post := func(path string, body object) (int, string) {
		t.Helper()
		code, raw, err := Post(t.Context(), f.root, path, wire(t, body))
		must(t, err)
		return code, string(raw)
	}
	file := []byte("release notes")
	digest := sha256.Sum256(file)
	_, raw := post(AttachStagePath, object{"version": 1, "page": id(1), "filename": "notes.txt", "source": encode(file)})
	var staged Staged
	must(t, json.Unmarshal([]byte(raw), &staged))
	attach := object{"version": 1, "page": id(1), "slot": staged.Slot, "sha256": hex.EncodeToString(digest[:])}
	// Sealed, but not uploaded: there is no object peer here.
	if code, raw := post(AttachPath, attach); code != 503 || !strings.Contains(raw, "UNAVAILABLE") {
		t.Fatal(code, raw)
	}
	func() {
		f.writer.Lock()
		defer f.writer.Unlock()
		v, err := f.owner.Read(t.Context(), id(1))
		must(t, err)
		p, err := f.owner.PrepareContent(t.Context(), v, f.local, id(50), colabdecoder.ContentEdit{Source: "second"})
		must(t, err)
		_, _, err = f.owner.Commit(t.Context(), p)
		must(t, err)
	}()
	if code, raw := post(AttachPath, attach); code != 409 || !strings.Contains(raw, `"COLAB_STALE_BASE"`) {
		t.Fatal(code, raw)
	}
	if code, raw := post(AttachPendingPath, object{"version": 1}); code != 200 || !strings.Contains(raw, `"slots":[]`) {
		t.Fatal("the slot outlived its base", code, raw)
	}
}

// commitPage writes one prepared publication straight through the page owner.
func (f *fixture) commitPage(t *testing.T, prepare func(*page.View) (*page.Publication, error)) {
	t.Helper()
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	p, err := prepare(v)
	must(t, err)
	_, _, err = f.owner.Commit(t.Context(), p)
	must(t, err)
}

func (f *fixture) comment(t *testing.T, w page.Writer, n int) {
	t.Helper()
	var value object
	must(t, json.Unmarshal(wire(t, object{"version": 1, "kind": "comment", "spaceId": f.Space(), "pageId": id(1), "epoch": "1", "senderDevice": w.ID, "revision": "1", "deleted": false, "deviceName": "Laptop", "at": "2", "messageId": id(n), "thread": object{"writer": w.ID, "id": w.ID}, "body": "hello"}), &value))
	f.commitPage(t, func(v *page.View) (*page.Publication, error) {
		return f.owner.PrepareOwn(t.Context(), v, w, id(n+100), []page.Record{{Root: "messages", Key: id(n) + ":1", Value: value}})
	})
}

func (f *fixture) editPage(t *testing.T, w page.Writer, n int) {
	t.Helper()
	f.commitPage(t, func(v *page.View) (*page.Publication, error) {
		return f.owner.PrepareContent(t.Context(), v, w, id(n), colabdecoder.ContentEdit{Source: fmt.Sprint("edit ", n)})
	})
}

func TestAnAttachBaseDoesNotFollowTheDiscussion(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	native := nativePage{f.Server}
	before, err := native.Capture(t.Context(), id(1))
	must(t, err)
	// A writer's first comment opens its stream, and the next one extends it.
	f.comment(t, f.local, 60)
	f.comment(t, f.local, 61)
	f.comment(t, page.Writer{ID: id(4), Seed: [32]byte{4}}, 62)
	after, err := native.Capture(t.Context(), id(1))
	must(t, err)
	if after.Writer.Revision == before.Writer.Revision {
		t.Error("the page revision missed a comment")
	}
	if after.Writer.Base != before.Writer.Base {
		t.Error("a comment moved the attach base")
	}
	// Another page is nothing to this one (#8178).
	f.otherPage(t, 70)
	other, err := native.Capture(t.Context(), id(1))
	must(t, err)
	if other.Writer.Revision != after.Writer.Revision || other.Writer.Base != after.Writer.Base {
		t.Error("another page moved the page revision or the attach base")
	}
}

// Every change that can make a sealed file wrong refuses both writes, which
// compare the base again inside the single writer.
func TestAnAttachRefusesEveryOtherChange(t *testing.T) {
	for _, row := range []struct {
		name   string
		closed bool // the page takes no writes at all afterwards
		change func(*testing.T, *fixture)
	}{
		{"an edit", false, func(t *testing.T, f *fixture) { f.editPage(t, f.local, 50) }},
		{"another writer's edit", false, func(t *testing.T, f *fixture) {
			f.editPage(t, page.Writer{ID: id(4), Seed: [32]byte{4}}, 50)
		}},
		{"a membership change", false, func(t *testing.T, f *fixture) {
			f.manage(t, "page.history", object{"pageId": id(1), "mode": "current"})
		}},
		{"a device's revocation", false, func(t *testing.T, f *fixture) { f.revoke(t, 4) }},
		{"an epoch advance", false, func(t *testing.T, f *fixture) {
			v, err := f.owner.Read(t.Context(), id(1))
			must(t, err)
			_, err = f.owner.AdvanceEpoch(t.Context(), v, id(51), uint64(time.Now().UnixMilli()))
			must(t, err)
		}},
		{"an archive", true, func(t *testing.T, f *fixture) { f.manage(t, "page.archive", object{"pageId": id(1)}) }},
		{"a deletion", true, func(t *testing.T, f *fixture) { f.manage(t, "page.delete", object{"pageId": id(1)}) }},
		{"a freeze", true, func(t *testing.T, f *fixture) {
			db, err := sql.Open("sqlite", filepath.Join(f.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
			must(t, err)
			defer db.Close()
			_, err = db.Exec("UPDATE streams SET frozen=1")
			must(t, err)
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			f := start(t)
			f.create(t)
			f.register(t, 4)
			native := nativePage{f.Server}
			cut, err := native.Capture(t.Context(), id(1))
			must(t, err)
			w := cut.Writer
			row.change(t, f)
			proof := colabmodel.AttachmentPublication{PageID: id(1), Source: colabmodel.AttachmentSource{Kind: "document", SourceDigest: hex.EncodeToString(w.SourceDigest[:])}}
			for write, err := range map[string]error{
				"proof": native.PublishProof(t.Context(), w.Base, proof),
				"list":  native.PublishList(t.Context(), id(1), w.Base, w.SourceDigest, colabmodel.DocumentAttachmentChange{}),
			} {
				if err == nil || !row.closed && !errors.Is(err, objectchannel.ErrStale) {
					t.Errorf("%s: %v", write, err)
				}
			}
		})
	}
}
