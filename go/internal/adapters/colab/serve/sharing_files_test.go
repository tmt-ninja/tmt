//go:build colabshare

package serve

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// addThere puts a picture on the only page of the service, as a visitor does.
func (h *fakeShare) addThere(t *testing.T, block, file string, data []byte) {
	t.Helper()
	h.Lock()
	defer h.Unlock()
	if h.files == nil {
		h.files = map[string][]byte{}
	}
	h.files[file] = data
	for _, p := range h.pages {
		b := maps.Clone(p["blocks"].(object)[id(12)].(object))
		b["pos"] = fmt.Sprintf("a%05d5", len(h.files))
		b["props"] = object{"images": []any{object{"src": "colab-attachment:" + file, "alt": "New"}}}
		p["blocks"].(object)[block] = b
	}
}

// pictureIn is the file that an image block of a page here shows.
func (f *fixture) pictureIn(t *testing.T, page, block string) []byte {
	t.Helper()
	v, err := f.owner.Read(t.Context(), page)
	must(t, err)
	b := v.Content["blocks"].(object)[block].(object)
	src := b["props"].(object)["images"].([]any)[0].(object)["src"].(string)
	body, err := json.Marshal(AttachReadRequest{Version: 1, Page: page, Attachment: src[len("colab-attachment:"):]})
	must(t, err)
	got, err := f.readAttachment(t.Context(), body)
	must(t, err)
	data, err := base64.RawURLEncoding.DecodeString(got.(AttachmentRead).Bytes)
	must(t, err)
	return data
}

func TestVisitorsFilesComeHomeOnce(t *testing.T) {
	f, attach := withFiles(t)
	h := sharesWith(t, f)
	old := attach("plan.png", []byte("old"))
	f.command(t, object{"op": "insert", "id": id(12), "type": "image", "props": object{"images": []any{object{"src": "colab-attachment:" + old, "alt": "Old"}}}})
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	h.addThere(t, id(41), id(71), []byte("first"))
	h.addThere(t, id(42), id(72), []byte("second"))
	h.addThere(t, id(12), old, []byte("old"))

	// An earlier try was cut off: one file is on the page, and of the other
	// there is only the publication record.
	p, w, err := f.sharedPage(id(1))
	must(t, err)
	home, err := w.Fetch(t.Context(), p)
	must(t, err)
	_, err = f.filesHome(t.Context(), w, &p, id(1), slices.DeleteFunc(slices.Clone(home.Files), func(file shares.File) bool { return file.ID != id(71) }))
	must(t, err)
	cutOff := errors.New("cut off")
	err = objectchannel.List(t.Context(), withoutList{nativePage{f.Server}, cutOff}, id(1), []objectchannel.File{{ID: id(72), Name: "photo.png", Data: []byte("second")}}, func(objectchannel.Upload, []byte) error { return nil })
	if !errors.Is(err, cutOff) {
		t.Fatal(err)
	}

	if stopped := f.guestAction(t, 101, "share.stop", object{}, 200); stopped["saved"] != nil || stopped["share"].(object)["shared"] != nil {
		t.Fatal(stopped)
	}
	for block, want := range map[string]string{id(12): "old", id(41): "first", id(42): "second"} {
		if got := f.pictureIn(t, id(1), block); !bytes.Equal(got, []byte(want)) {
			t.Errorf("%s: %q", block, got)
		}
	}
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	if n := len(v.AttachmentCandidates()); n != 3 {
		t.Fatal("files of the page:", n)
	}
}

func TestANewPageGetsItsFilesToo(t *testing.T) {
	f, attach := withFiles(t)
	h := sharesWith(t, f)
	old := attach("plan.png", []byte("old"))
	f.command(t, object{"op": "insert", "id": id(12), "type": "image", "props": object{"images": []any{object{"src": "colab-attachment:" + old, "alt": "Old"}}}})
	f.command(t, object{"op": "insert", "id": id(13), "type": "paragraph", "text": "Deleted here, and kept."})
	f.command(t, object{"op": "delete", "id": id(13)})
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	h.addThere(t, id(12), old, []byte("old"))
	h.addThere(t, id(41), id(71), []byte("new"))
	h.Lock()
	for _, p := range h.pages {
		blocks := p["blocks"].(object)
		for n := range 5 { // together more than one change holds
			b := maps.Clone(blocks[id(typedBlock)].(object))
			b["pos"], b["text"] = fmt.Sprintf("a%05d5", n), object{"s": strings.Repeat("x", 60<<10), "marks": []any{}}
			blocks[id(1000+n)] = b
		}
	}
	h.Unlock()
	saved, _ := f.guestAction(t, 101, "share.stop", object{}, 200)["saved"].(string)
	if saved == "" {
		t.Fatal("the text went into the page it came from")
	}
	for block, want := range map[string]string{id(12): "old", id(41): "new"} {
		if got := f.pictureIn(t, saved, block); !bytes.Equal(got, []byte(want)) {
			t.Errorf("%s: %q", block, got)
		}
	}
	if text(f.blocks(t)[id(typedBlock)]) != "Start." {
		t.Fatal("the page here changed")
	}
}

func TestAsManyFilesAsAPageHoldsComeHome(t *testing.T) {
	f, attach := withFiles(t)
	h := sharesWith(t, f)
	old := attach("plan.png", []byte("old"))
	attach("unshown.png", []byte("With this one the files find no room here."))
	f.command(t, object{"op": "insert", "id": id(12), "type": "image", "props": object{"images": []any{object{"src": "colab-attachment:" + old, "alt": "Old"}}}})
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	h.addThere(t, id(12), old, []byte("old"))
	const added = colabmodel.DocumentAttachments - 1
	for n := range added {
		h.addThere(t, id(1000+n), id(2000+n), []byte(fmt.Sprint("new ", n)))
	}
	// Not over the test's connection, which waits six seconds only.
	stopped, err := f.applySharing(t.Context(), "share.stop", id(1), []byte("{}"))
	must(t, err)
	saved, _ := stopped["saved"].(string)
	if saved == "" {
		t.Fatal(stopped)
	}
	for _, n := range []int{0, 63, added - 1} {
		if got := f.pictureIn(t, saved, id(1000+n)); string(got) != fmt.Sprint("new ", n) {
			t.Errorf("%d: %q", n, got)
		}
	}
	for page, want := range map[string]int{saved: colabmodel.DocumentAttachments, id(1): 2} {
		v, err := f.owner.Read(t.Context(), page)
		must(t, err)
		if n := len(v.AttachmentCandidates()); n != want {
			t.Errorf("files of %s: %d, not %d", page, n, want)
		}
	}
}
