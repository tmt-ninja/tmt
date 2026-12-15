package serve

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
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
