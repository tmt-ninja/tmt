//go:build colabshare

package serve

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagefile"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/extobjects"
)

type withoutList struct {
	nativePage
	err error
}

func (w withoutList) PublishList(context.Context, string, string, [32]byte, colabmodel.DocumentAttachmentChange) error {
	return w.err
}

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
	_, err = f.filesHome(t.Context(), w, p, id(1), slices.DeleteFunc(slices.Clone(home.Files), func(file shares.File) bool { return file.ID != id(71) }), time.Now().Add(time.Minute))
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
	f.filesWithin = time.Hour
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
	if got := f.pictureIn(t, saved, id(12)); string(got) != "old" {
		t.Errorf("%q", got)
	}
	if here := f.blocks(t); len(here) != 2 || text(here[id(typedBlock)]) != "Start." {
		t.Error("the page here changed:", len(here))
	}
	for page, want := range map[string]int{saved: colabmodel.DocumentAttachments, id(1): 2} {
		v, err := f.owner.Read(t.Context(), page)
		must(t, err)
		if n := len(v.AttachmentCandidates()); n != want {
			t.Errorf("files of %s: %d, not %d", page, n, want)
		}
	}
}

func TestAPageHasRoomForFilesUpToBothLimits(t *testing.T) {
	const large = colabmodel.AttachmentPlaintextBytes
	page := func(count int, bytes string) []colabmodel.AttachmentDescriptor {
		return slices.Repeat([]colabmodel.AttachmentDescriptor{{PlaintextBytes: bytes}}, count)
	}
	for _, c := range []struct {
		listed []colabmodel.AttachmentDescriptor
		more   []uint64
		room   bool
	}{
		{page(127, "1"), []uint64{1}, true},
		{page(127, "1"), []uint64{1, 1}, false},
		{page(3, fmt.Sprint(large)), []uint64{large, large, large, large}, true},
		{page(4, fmt.Sprint(large)), []uint64{large, large, large, large}, false},
		{nil, slices.Repeat([]uint64{large}, 8), false},
	} {
		if room, err := pagefile.Room(c.listed, pagefile.PageBytes, c.more...); err != nil || room != c.room {
			t.Error(len(c.listed), len(c.more), room, err)
		}
	}
}

func TestAStopThatTakesTooLongSaysThatItGoesOn(t *testing.T) {
	f, attach := withFiles(t)
	h := sharesWith(t, f)
	old := attach("plan.png", []byte("old"))
	f.command(t, object{"op": "insert", "id": id(12), "type": "image", "props": object{"images": []any{object{"src": "colab-attachment:" + old, "alt": "Old"}}}})
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	h.addThere(t, id(12), old, []byte("old"))
	h.addThere(t, id(41), id(71), []byte("new"))
	ctx, cancel := context.WithCancel(t.Context())
	h.Lock()
	h.fail = func(_, path string) int {
		if strings.HasSuffix(path, id(71)) {
			cancel()
		}
		return 0
	}
	h.Unlock()
	_, err := f.applySharing(ctx, "share.stop", id(1), []byte("{}"))
	if refused := (codedError{}); !errors.As(err, &refused) || refused.code != "COLAB_SHARE_UNFINISHED" {
		t.Fatal(err)
	}
	if stopped := f.guestAction(t, 101, "share.stop", object{}, 200); stopped["saved"] != nil {
		t.Fatal(stopped)
	}
	if got := f.pictureIn(t, id(1), id(41)); string(got) != "new" {
		t.Fatal(string(got))
	}
}

func TestAStopPausesBetweenTheStepsOfItsFiles(t *testing.T) {
	f, attach := withFiles(t)
	h := sharesWith(t, f)
	old := attach("plan.png", []byte("old"))
	f.command(t, object{"op": "insert", "id": id(12), "type": "image", "props": object{"images": []any{object{"src": "colab-attachment:" + old, "alt": "Old"}}}})
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	h.addThere(t, id(12), old, []byte("old"))
	const added = 40 // sixteen a step
	for n := range added {
		h.addThere(t, id(1000+n), id(2000+n), []byte(fmt.Sprint("new ", n)))
	}
	f.filesWithin = 0
	for range 3 {
		_, err := f.applySharing(t.Context(), "share.stop", id(1), []byte("{}"))
		if refused := (codedError{}); !errors.As(err, &refused) || refused.code != "COLAB_SHARE_UNFINISHED" {
			t.Fatal(err)
		}
	}
	if stopped := f.guestAction(t, 102, "share.stop", object{}, 200); stopped["saved"] != nil {
		t.Fatal(stopped)
	}
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	here := map[string]bool{}
	for _, c := range v.AttachmentCandidates() {
		here[c.Descriptor.AttachmentID] = true
	}
	for n := range added {
		if !here[id(2000+n)] {
			t.Error("not at home:", n)
		}
	}
	client, _ := f.objects.Current()
	used, err := client.Usage(t.Context(), id(1), func(context.Context, string) (objectchannel.Policy, error) {
		return objectchannel.Policy{Space: f.Space()}, nil
	})
	must(t, err)
	if len(here) != added+1 || used.Entries != added+1 {
		t.Fatal(len(here), used)
	}
}

func TestAPageOnItsWayHomeHoldsUpNoOther(t *testing.T) {
	f, h := sharingFixture(t)
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	other := shares.Page{ID: id(2), Workspace: "home", Remote: id(3), State: shares.Shared, Addresses: []shares.Address{shares.NewAddress(shares.Browser, true, "")}}
	must(t, f.keep(t.Context(), other))
	asked := false
	h.fail = func(method, path string) int {
		if asked || method != "GET" || path == "pages" {
			return 0
		}
		asked = true
		h.Unlock() // the service answers others while it sends the page
		defer h.Lock()
		done := make(chan error, 1)
		go func() {
			_, err := f.applySharing(t.Context(), "share.end", other.ID, []byte(`{"address":"`+other.Addresses[0].ID+`"}`))
			if err == nil {
				_, err = f.applySharing(t.Context(), "share.read", id(1), []byte("{}"))
			}
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(4 * time.Second):
			t.Error("another page waited")
		}
		return 0
	}
	f.guestAction(t, 101, "share.stop", object{}, 200)
	list, err := shares.Read(f.root)
	must(t, err)
	if left, err := list.Page(other.ID); !asked || err != nil || len(left.Addresses) != 0 || len(list.Pages) != 1 {
		t.Fatal(asked, err, list.Pages)
	}
}

func TestAFullStoreAtHomeIsNamed(t *testing.T) {
	for limit, elsewhere := range map[extobjects.Limit]bool{extobjects.LimitNamespaceBytes: true, extobjects.LimitExtensionBytes: false} {
		err := error(objectchannel.Refusal{Failure: extobjects.ErrorCode{Code: extobjects.CodeCapacity, Limit: limit}})
		if refused := (codedError{}); doesNotFit(err) != elsewhere || !errors.As(sharingRefusal(err), &refused) || refused.code != "COLAB_SHARE_NO_ROOM" {
			t.Error(limit, err)
		}
	}
}
