//go:build colabshare

package serve

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/sharepage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/shares"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

// grown is a page of n blocks with text of one length, below one that it has.
func grown(blocks object, n, length int) object {
	all := maps.Clone(blocks)
	for i := 0; len(all) < n; i++ {
		b := maps.Clone(blocks[id(typedBlock)].(object))
		b["pos"], b["text"] = fmt.Sprintf("a%05d5", i), object{"s": strings.Repeat("x", length), "marks": []any{}}
		all[id(10_000+i)] = b
	}
	return all
}

// saidThere has a comment for each text. The last one was made first.
func (h *fakeShare) saidThere(texts ...string) {
	h.Lock()
	defer h.Unlock()
	for _, p := range h.pages {
		threads := []any{}
		for n, body := range texts {
			at := strconv.Itoa((len(texts) - n) * 60_000)
			threads = append(threads, object{"id": id(60 + n), "at": at, "comments": []any{object{"id": id(500 + n), "at": at, "deviceName": "Sam", "body": body}}})
		}
		p["threads"] = threads
	}
}

func (f *fixture) lists(t *testing.T, page string) (said []string) {
	t.Helper()
	v, err := f.owner.Read(t.Context(), page)
	must(t, err)
	blocks := v.Content["blocks"].(object)
	order := slices.SortedFunc(maps.Keys(blocks), func(a, b string) int {
		return strings.Compare(str(blocks[a].(object)["pos"]), str(blocks[b].(object)["pos"]))
	})
	for _, block := range order {
		said = append(said, text(blocks[block]))
	}
	return said
}

func TestAPageNearItsLimitComesHomeWithItsComments(t *testing.T) {
	for _, count := range []int{2047, 2048} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			f, h := sharingFixture(t)
			must(t, f.Server.fill(t.Context(), id(1), grown(f.blocks(t), count, 1)))
			f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
			h.Lock()
			for _, p := range h.pages {
				p["blocks"].(object)[id(typedBlock)].(object)["text"] = object{"s": "Changed there.", "marks": []any{}}
			}
			h.Unlock()
			h.saidThere("Third.", "Sec\x00ond\r\nline <&>.", "First.")
			// The service does not delete its copy at once.
			h.Lock()
			h.fail = func(method, path string) int {
				if method == "DELETE" && !strings.HasSuffix(path, "addresses") {
					return 503
				}
				return 0
			}
			h.Unlock()
			first := f.guestAction(t, 101, "share.stop", object{}, 200)
			if first["undeleted"] != true {
				t.Fatal(first)
			}
			h.Lock()
			h.fail = nil
			h.Unlock()
			stopped := f.guestAction(t, 102, "share.stop", object{}, 200)
			pages, _ := stopped["comments"].([]any)
			if stopped["saved"] != nil || stopped["undeleted"] != nil || len(pages) != 1 || !reflect.DeepEqual(first["comments"], stopped["comments"]) || stopped["share"].(object)["shared"] != nil {
				t.Fatal(stopped)
			}
			if blocks := f.blocks(t); len(blocks) != count || text(blocks[id(typedBlock)]) != "Changed there." {
				t.Fatal(len(blocks), text(blocks[id(typedBlock)]))
			}
			want := []string{"Comments made while this page was shared", "Sam, 1970-01-01 00:01 UTC: First.", "Sam, 1970-01-01 00:02 UTC: Second\nline <&>.", "Sam, 1970-01-01 00:03 UTC: Third."}
			if said := f.lists(t, pages[0].(string)); !slices.Equal(said, want) {
				t.Fatalf("%q", said)
			}
		})
	}
}

func TestAPageWithTooManyChangesTakesItsTextHome(t *testing.T) {
	f, h := sharingFixture(t)
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	f.fill(t)
	h.Lock()
	for _, p := range h.pages {
		p["blocks"].(object)[id(typedBlock)].(object)["text"] = object{"s": "Changed there.", "marks": []any{}}
	}
	h.Unlock()
	if stopped := f.guestAction(t, 101, "share.stop", object{}, 200); stopped["saved"] != nil {
		t.Fatal(stopped)
	}
	if got := text(f.blocks(t)[id(typedBlock)]); got != "Changed there." {
		t.Fatal(got)
	}
	if u := f.usage(t); u.Updates >= u.UpdateLimit {
		t.Fatal("not combined:", u)
	}
}

func TestAStopGoesOnAfterADecoderWasTooSlow(t *testing.T) {
	f, h := sharingFixture(t)
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	h.Lock()
	for _, p := range h.pages {
		p["blocks"] = grown(p["blocks"].(object), 2048, 1)
		p["blocks"].(object)[id(typedBlock)].(object)["text"] = object{"s": "Changed there.", "marks": []any{}}
	}
	h.Unlock()
	h.saidThere("First.") // it gets a page of its own, which a decoder makes
	must(t, f.owner.Decoder.SetDeadline(time.Nanosecond))
	if _, err := f.applySharing(t.Context(), "share.stop", id(1), []byte("{}")); !errors.Is(err, errUnfinished) {
		t.Fatal(err) // which the serve answers by going on
	}
	must(t, f.owner.Decoder.SetDeadline(heldDeadline))
	stopped, err := f.applySharing(t.Context(), "share.stop", id(1), []byte("{}"))
	must(t, err)
	if pages, _ := stopped["comments"].([]string); len(pages) != 1 {
		t.Fatal(stopped)
	}
	if got := text(f.blocks(t)[id(typedBlock)]); got != "Changed there." {
		t.Fatal(got)
	}
}

func TestFourMegabytesOfTextComeHome(t *testing.T) {
	for name, count := range map[string]int{"long blocks": 66, "many blocks": 2048} {
		t.Run(name, func(t *testing.T) {
			f, h := sharingFixture(t)
			must(t, f.owner.Decoder.SetDeadline(heldDeadline)) // this is about the size, also on a busy host
			f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
			var whole object
			h.Lock()
			for _, p := range h.pages {
				first := p["blocks"].(object)
				size := func(length int) int {
					raw, err := json.Marshal(grown(first, count, length))
					must(t, err)
					return len(raw)
				}
				whole = grown(first, count, ((4<<20)-size(0))/(count-1))
				p["blocks"] = whole
			}
			h.Unlock()
			if raw, _ := json.Marshal(whole); len(raw) < 4<<20-1<<12 || pageschema.ValidateBlocks(whole) != nil {
				t.Fatal("not a page at its limit:", len(raw))
			}
			h.saidThere(strings.Repeat("c", 16<<10), "Short.")
			// Not over the test's connection, which waits six seconds only.
			stopped, err := f.applySharing(t.Context(), "share.stop", id(1), []byte("{}"))
			must(t, err)
			saved, _ := stopped["saved"].(string)
			pages, _ := stopped["comments"].([]string)
			if saved == "" || len(pages) != 1 {
				t.Fatal(saved, pages)
			}
			v, err := f.owner.Read(t.Context(), saved)
			must(t, err)
			got, _ := json.Marshal(v.Content["blocks"])
			if want, _ := json.Marshal(whole); string(got) != string(want) {
				t.Fatal("the text differs:", len(got), len(want))
			}
			if said := f.lists(t, pages[0]); len(said) != 3 {
				t.Fatal(len(said))
			}
			// The new page is as large, and the service cannot make it at once.
			h.Lock()
			h.fail = func(method, path string) int {
				if makesAPage(method, path) {
					return 503
				}
				return 0
			}
			h.Unlock()
			_, err = f.applySharing(t.Context(), "share.start", saved, []byte(`{"workspace":"home"}`))
			if refused := (codedError{}); !errors.As(err, &refused) || refused.code != "COLAB_SHARE_TOO_LARGE" {
				t.Fatal(err)
			}
			must(t, f.Server.fill(t.Context(), saved, object{})) // it is not closed
		})
	}
}

func TestTakeHomeAPageNearItsLimits(t *testing.T) {
	for name, c := range map[string]struct{ count, length int }{"many": {2000, 1 << 10}, "long": {128, 16 << 10}} {
		t.Run(name, func(t *testing.T) {
			f, h := sharingFixture(t)
			must(t, f.owner.Decoder.SetDeadline(heldDeadline)) // this is about the size, also on a busy host
			f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
			var whole object
			h.Lock()
			for _, p := range h.pages {
				first := p["blocks"].(object)
				raw, err := json.Marshal(grown(first, 2048, 0))
				must(t, err)
				whole = grown(first, 2048, ((4<<20)-len(raw))/2047)
				p["blocks"] = whole
			}
			h.Unlock()
			if raw, _ := json.Marshal(whole); len(raw) < 4<<20-1<<12 || pageschema.ValidateBlocks(whole) != nil {
				t.Fatal("not a page at its limit:", len(raw))
			}
			body := strings.Repeat(`"`, c.length)
			h.saidThere(slices.Repeat([]string{body}, c.count)...)
			// Not over the test's connection, which waits six seconds only.
			stopped, err := f.applySharing(t.Context(), "share.stop", id(1), []byte("{}"))
			must(t, err)
			saved, _ := stopped["saved"].(string)
			v, err := f.owner.Read(t.Context(), saved)
			must(t, err)
			got, _ := json.Marshal(v.Content["blocks"])
			if want, _ := json.Marshal(whole); string(got) != string(want) {
				t.Fatal("the text differs:", len(got), len(want))
			}
			home := 0
			for _, page := range stopped["comments"].([]string) {
				for _, said := range f.lists(t, page) {
					if strings.HasSuffix(said, ": "+body) {
						home++
					}
				}
			}
			if home != c.count {
				t.Fatal("came home:", home)
			}
		})
	}
}

func TestCommentsGetAsManyPagesAsTheyNeed(t *testing.T) {
	comments := func(n, length int) []any {
		out := []any{object{"text": "Heading"}}
		for range n {
			out = append(out, object{"text": strings.Repeat("c", length)})
		}
		return out
	}
	for _, c := range []struct{ n, length, pages int }{{0, 0, 0}, {1, 5, 1}, {1500, 5, 1}, {1501, 5, 2}, {300, 16 << 10, 3}, {2000, 1 << 10, 2}} {
		all := 0
		var given []any
		if c.n > 0 {
			given = comments(c.n, c.length)
		}
		parts := commentPages(given)
		for _, part := range parts {
			all += len(part) - 1
			if part[0].(object)["text"] != "Heading" || len(part) < 2 {
				t.Errorf("%+v: %d", c, len(part))
			}
		}
		if len(parts) != c.pages || all != c.n {
			t.Errorf("%+v: %d pages, %d comments", c, len(parts), all)
		}
	}
}

// An earlier build made this page of comments, and was cut off before the page
// here was open again.
func TestCommentsThatAreHomeAlreadyComeOnce(t *testing.T) {
	f, h := sharingFixture(t)
	must(t, f.Server.fill(t.Context(), id(1), grown(f.blocks(t), 2048, 1)))
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	p, _, err := f.sharedPage(id(1))
	must(t, err)
	comment := func(writer, n int, body string) object {
		return object{"writer": id(writer), "id": id(n), "at": "60000", "deviceName": "Sam", "body": body}
	}
	thread := func(writer, n int, comments ...any) object {
		return object{"writer": id(writer), "id": id(n), "at": "60000", "comments": comments}
	}
	h.Lock()
	h.pages[p.Remote]["threads"] = []any{thread(201, 60, comment(201, 60, "One."), comment(202, 60, "Two."), comment(202, 61, "Three.")), thread(203, 60, comment(203, 60, "Four."))}
	h.Unlock()
	line := func(n int, body string) object {
		return object{"op": "insert", "id": workID("share-comment", p.Remote, id(60)+id(n)), "type": "list", "text": "Sam, 1970-01-01 00:01 UTC: " + body}
	}
	const heading = "Comments made while this page was shared"
	var before shares.Home
	before.Meta.Title = "Comments: Page"
	made, err := f.newHome(t.Context(), "share-comments", p.Remote+"0", &before,
		[]any{object{"op": "insert", "id": workID("share-comment", p.Remote, "heading"), "type": "heading", "text": heading}, line(60, "One."), line(61, "Three.")}, nil)
	must(t, err)

	stopped := f.guestAction(t, 101, "share.stop", object{}, 200)
	if pages, _ := stopped["comments"].([]any); len(pages) != 1 || pages[0] != made {
		t.Fatal(stopped)
	}
	said := f.lists(t, made)
	slices.Sort(said)
	want := []string{heading, "Sam, 1970-01-01 00:01 UTC: Four.", "Sam, 1970-01-01 00:01 UTC: One.", "Sam, 1970-01-01 00:01 UTC: Three.", "Sam, 1970-01-01 00:01 UTC: Two."}
	if !slices.Equal(said, want) {
		t.Fatalf("%q", said)
	}
}

// A full page still comes home whole: as much text as a page takes, every
// comment, and as many files. These comments reach both limits, and each of their
// letters takes more than its one byte in JSON.
func TestAFullSharedPageComesHomeWhole(t *testing.T) {
	const each = pagerecord.CommentsText / pagerecord.PageComments
	ctx := t.Context()
	f, _ := withFiles(t)
	f.filesWithin = time.Hour
	must(t, f.owner.Decoder.SetDeadline(heldDeadline)) // this is about the size, also on a busy host
	s := startShare(t, newShareFolder(t))
	_, err := shares.Change(ctx, f.root, func(w *shares.Workspaces) error {
		return w.Add(shares.Workspace{Name: "home", Address: s.base, Key: s.ownerKey})
	})
	must(t, err)
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	remote := must2(s.pages.List(ctx))(t)[0]
	address := remote.Open[0]
	visit := s.pages.Visit(address)

	insert := func(ops []any) error {
		_, _, err := visit.Edit(ctx, must2(visit.Read(ctx))(t).Revision, object{"kind": "blocks", "action": "block.batch", "body": object{"ops": ops}})
		return err
	}
	// As much text in each block as leaves room for all of them, and for the
	// one with the files. A position is a few bytes longer here.
	empty := len(wire(t, blocksOf(t, object{"op": "insert", "id": id(10_000), "type": "paragraph", "text": ""}))) + 16
	length := (4<<20-8<<10)/2046 - empty
	for added := 0; added < 2046; {
		var ops []any
		for n := range min(128, 2046-added) {
			ops = append(ops, object{"op": "insert", "id": id(10_000 + added + n), "type": "paragraph", "text": strings.Repeat("x", length)})
		}
		must(t, insert(ops))
		added += len(ops)
	}
	var shown []any
	large := bytes.Repeat([]byte("f"), pagemodel.AttachmentPlaintextBytes)
	for n := range 6 {
		must(t, s.pages.AddFile(ctx, address.ID, sharepage.File{ID: id(41 + n), Name: "a.bin", Data: large}, time.Now()))
		shown = append(shown, object{"name": "a.bin", "href": "colab-attachment:" + id(41+n)})
	}
	if err = s.pages.AddFile(ctx, address.ID, sharepage.File{ID: id(48), Name: "a.bin", Data: large}, time.Now()); !errors.Is(err, sharepage.ErrFiles) {
		t.Fatal("the page takes more files:", err)
	}
	must(t, insert([]any{object{"op": "insert", "id": id(12), "type": "image", "props": object{"variant": "file", "files": shown}}}))

	p := must2(s.pages.Page(ctx, remote.ID))(t)
	comment := pagerecord.GuestComment{Block: id(typedBlock), Body: strings.Repeat(`"`, each)}
	say := func(n int) error {
		return p.Comment(ctx, pageowner.Commenter{Address: address.ID, Person: id(sam), Name: "Sam"}, id(20_000+n), comment, time.Now())
	}
	// All but the last go straight to the store, which counts them: placing one
	// reads all others first.
	stored := &pagerecord.Page{ID: remote.ID, Handle: p.Handle()}
	writer := pageowner.WriterOf(p.Handle(), address.ID, id(sam))
	for n := range pagerecord.PageComments - 1 {
		placed, err := comment.Place(nil, func(string) bool { return true }, writer, [2]string{id(20_000 + n), id(20_000 + n)})
		must(t, err)
		must(t, s.addresses().Say(ctx, stored, pagerecord.Said{Guest: address.ID, Writer: writer, Name: "Sam", At: uint64(time.Now().UnixMilli()), Placed: placed}))
	}
	must(t, say(pagerecord.PageComments-1))
	if err = say(pagerecord.PageComments); !errors.Is(err, pagerecord.ErrFull) {
		t.Fatal("the page takes more comments:", err)
	}
	there, _ := p.View()
	size := len(wire(t, there.Blocks))
	t.Logf("%d blocks, %d bytes, %d comments", len(there.Blocks), size, pagerecord.PageComments)
	if len(there.Blocks) != 2048 || size < 4<<20-64<<10 {
		t.Fatal("not a page at its limits")
	}

	// Not over the test's connection, which waits six seconds only.
	stopped, err := f.applySharing(ctx, "share.stop", id(1), []byte("{}"))
	must(t, err)
	home, _ := stopped["saved"].(string)
	if home == "" {
		home = id(1)
	}
	v := must2(f.owner.Read(ctx, home))(t)
	blocks := v.Content["blocks"].(object)
	if len(blocks) != len(there.Blocks) {
		t.Fatal("blocks:", len(blocks))
	}
	for block, want := range there.Blocks {
		if text(blocks[block]) != text(want) {
			t.Fatal("the text of a block differs", block)
		}
	}
	if files := v.AttachmentCandidates(); len(files) != 6 {
		t.Fatal("files:", len(files))
	}
	said := 0
	for _, list := range stopped["comments"].([]string) {
		for _, one := range f.lists(t, list) {
			if strings.HasSuffix(one, ": "+strings.Repeat(`"`, each)) {
				said++
			}
		}
	}
	if said != pagerecord.PageComments {
		t.Fatal("comments:", said)
	}
	if left := must2(s.pages.List(ctx))(t); len(left) != 0 {
		t.Fatal("the page is still there", left)
	}
}
