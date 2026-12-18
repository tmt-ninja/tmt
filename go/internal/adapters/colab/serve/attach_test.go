package serve

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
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
	page := nativePage{f.Server}
	cut, err := page.Capture(t.Context(), id(1))
	must(t, err)
	w := cut.Writer
	if w.Context.Kind != "asset" || w.Context.AuthorDevice != f.local.ID || w.Context.Epoch != "1" || w.Revision != after.Revision || w.SourceDigest != sha256.Sum256([]byte("first")) || len(cut.Listed) != 0 {
		t.Fatalf("%+v", cut)
	}
	err = page.PublishList(t.Context(), id(1), "stale", w.SourceDigest, colabmodel.DocumentAttachmentChange{})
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
