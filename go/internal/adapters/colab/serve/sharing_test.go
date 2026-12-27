//go:build colabshare

package serve

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// fakeShare answers as a share service does, and can be down.
type fakeShare struct {
	sync.Mutex
	pages    map[string]object
	receipts map[string]string
	open     map[string][]object
	files    map[string][]byte // of every page, by ID
	asked    []string
	fail     func(method, path string) int
}

func (h *fakeShare) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.Lock()
	defer h.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/owner/")
	h.asked = append(h.asked, r.Method+" "+path)
	if h.fail != nil {
		if status := h.fail(r.Method, path); status != 0 {
			w.WriteHeader(status)
			code := "UNAVAILABLE"
			switch status {
			case 507:
				code = shareDisk
			case 429:
				code = "SHARE_DAILY_LIMIT"
			case 530: // Cloudflare's own page, before the service is reached
				_, _ = w.Write([]byte("error code: 1027"))
				return
			}
			_ = json.NewEncoder(w).Encode(object{"code": code})
			return
		}
	}
	answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	parts := strings.Split(path, "/")
	switch what := r.Method + " " + parts[0]; {
	case path == "pages":
		pages := []object{}
		for id := range h.pages {
			pages = append(pages, object{"page": id, "addresses": append([]object{}, h.open[id]...)})
		}
		answer(object{"version": 1, "pages": pages})
	case what == "POST pages" && len(parts) == 2:
		form, _ := r.MultipartReader()
		part, _ := form.NextPart()
		var given object
		raw, _ := io.ReadAll(part)
		_ = json.Unmarshal(raw, &given)
		h.pages[parts[1]], h.receipts[parts[1]] = given, hashOf(raw)
		for _, a := range given["addresses"].([]any) {
			h.open[parts[1]] = append(h.open[parts[1]], a.(object))
		}
		w.WriteHeader(204)
	case what == "POST pages" && parts[2] == "stage":
		answer(shares.Standing{State: "staged"})
	case what == "POST pages" && parts[2] == "freeze":
		if h.pages[parts[1]] == nil {
			w.WriteHeader(404)
			answer(object{"code": "NOT_FOUND"})
			return
		}
		answer(object{"revision": 1})
	case what == "POST pages":
		var a object
		_ = json.NewDecoder(r.Body).Decode(&a)
		h.open[parts[1]] = append(h.open[parts[1]], a)
		w.WriteHeader(204)
	case what == "DELETE pages" && len(parts) == 4:
		h.open[parts[1]] = slices.DeleteFunc(h.open[parts[1]], func(a object) bool { return a["id"] == parts[3] })
		w.WriteHeader(204)
	case what == "GET pages" && len(parts) == 3:
		at := shares.Standing{State: "none"}
		if h.pages[parts[1]] != nil {
			at = shares.Standing{State: "live", Receipt: h.receipts[parts[1]], Revision: 1}
		}
		answer(at)
	case h.pages[parts[1]] == nil && r.Method == "DELETE":
		w.WriteHeader(204)
	case h.pages[parts[1]] == nil:
		w.WriteHeader(404)
		answer(object{"code": "NOT_FOUND"})
	case what == "DELETE pages" && len(parts) == 3:
		delete(h.open, parts[1])
		w.WriteHeader(204)
	case what == "DELETE pages":
		if len(h.open[parts[1]]) > 0 {
			w.WriteHeader(409)
			answer(object{"code": "SHARE_OPEN"})
			return
		}
		delete(h.pages, parts[1])
		w.WriteHeader(204)
	case len(parts) == 4:
		_, _ = w.Write(h.files[parts[3]])
	default:
		p, files := h.pages[parts[1]], []any{}
		for id, data := range h.files {
			name := "photo.png"
			if sent, _ := p["files"].([]any); sent != nil {
				for _, f := range sent { // one that went out keeps its name
					if f.(object)["id"] == id {
						name = f.(object)["name"].(string)
					}
				}
			}
			files = append(files, object{"id": id, "name": name, "bytes": len(data), "sha256": hashOf(data)})
		}
		threads := p["threads"]
		if threads == nil {
			threads = []any{}
		}
		answer(object{"meta": object{"title": p["title"]}, "blocks": p["blocks"], "threads": threads, "replies": []any{}, "files": files, "revision": 1})
	}
}

// makesAPage tells the request that publishes a page from the others.
func makesAPage(method, path string) bool {
	return method == "POST" && strings.Count(path, "/") == 1
}

func sharingFixture(t *testing.T) (*fixture, *fakeShare) {
	t.Helper()
	f := typedFixture(t)
	return f, sharesWith(t, f)
}

// sharesWith gives a Colab a workspace whose service is a fake one.
func sharesWith(t *testing.T, f *fixture) *fakeShare {
	t.Helper()
	h := &fakeShare{pages: map[string]object{}, receipts: map[string]string{}, open: map[string][]object{}}
	service := httptest.NewServer(h)
	t.Cleanup(service.Close)
	_, err := shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error {
		return w.Add(shares.Workspace{Name: "home", Address: service.URL, Key: strings.Repeat("A", 43)})
	})
	must(t, err)
	return h
}

func (f *fixture) blocks(t *testing.T) object {
	t.Helper()
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	return v.Content["blocks"].(object)
}

func text(block any) string {
	b, _ := block.(object)
	v, _ := b["text"].(object)
	return str(v["s"])
}

// try is a block edit of the command line that may be refused.
func (f *fixture) try(t *testing.T, op object) error {
	exe, err := os.Executable()
	must(t, err)
	_, err = Edit(t.Context(), f.root, exe, id(1), colabmodel.NewGeneratedID(), func(*page.View) (colabdecoder.ContentEdit, error) {
		return colabdecoder.ContentEdit{Structured: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{op}}}}, nil
	})
	return err
}

func TestAPageGoesToTheServiceAndComesBackIntoTheSamePage(t *testing.T) {
	f, h := sharingFixture(t)
	f.command(t, object{"op": "insert", "id": id(31), "type": "paragraph", "text": "Deleted before."})
	f.command(t, object{"op": "delete", "id": id(31)})

	read := f.guestAction(t, 100, "share.read", object{}, 200)["share"].(object)
	if read["shared"] != nil || read["goes"].(object)["pictures"] != 0.0 || len(read["workspaces"].([]any)) != 1 || strings.Contains(string(wire(t, read)), "AAAA") {
		t.Fatal(read)
	}
	started := f.guestAction(t, 101, "share.start", object{"workspace": "home"}, 200)["share"].(object)["shared"].(object)
	address := started["addresses"].([]any)[0].(object)
	if started["reachable"] != true || address["right"] != "edit" || address["client"] != "browser" || len(address) != 3 {
		t.Fatal(started)
	}
	list, err := shares.Read(f.root)
	must(t, err)
	remote := list.Pages[0].Remote
	sent := string(wire(t, h.pages[remote]))
	if !strings.Contains(sent, "Start.") || strings.Contains(sent, "Deleted before.") || strings.Contains(sent, list.Pages[0].Addresses[0].Secret) || remote == id(1) {
		t.Fatal(sent)
	}
	f.guestAction(t, 102, "share.start", object{"workspace": "home"}, 409)

	// Nobody changes it here.
	if err := f.try(t, object{"op": "insert", "id": id(32), "type": "paragraph", "text": "No."}); err != pageowner.ErrShared {
		t.Fatal(err)
	}
	for _, operation := range []string{"page.delete", "page.archive"} {
		m := Management{Page: id(1), ID: colabmodel.NewGeneratedID(), Operation: operation, Payload: encode(wire(t, object{"pageId": id(1)}))}
		exe, _ := os.Executable()
		if _, _, err := Manage(t.Context(), f.root, exe, m); err != pageowner.ErrShared {
			t.Fatal(operation, err)
		}
	}

	added := f.guestAction(t, 103, "share.address", object{"right": "view", "client": "mcp", "name": "Robin"}, 200)
	rows := added["share"].(object)["shared"].(object)["addresses"].([]any)
	if len(rows) != 2 || rows[1].(object)["name"] != "Robin" || added["address"] != nil || strings.Contains(string(wire(t, added)), "/mcp/") {
		t.Fatal(added)
	}
	mcp := rows[1].(object)["id"]
	if url := f.guestAction(t, 104, "share.copy", object{"address": mcp}, 200)["url"].(string); !strings.Contains(url, "/mcp/"+remote+"/") {
		t.Fatal(url)
	}
	if left := f.guestAction(t, 105, "share.end", object{"address": mcp}, 200)["share"].(object)["shared"].(object)["addresses"].([]any); len(left) != 1 {
		t.Fatal(left)
	}
	f.guestAction(t, 106, "share.end", object{"address": mcp}, 404)
	f.guestAction(t, 107, "share.address", object{"right": "own", "client": "browser"}, 400)

	h.Lock()
	h.pages[remote]["title"] = "New title"
	h.pages[remote]["blocks"].(object)[id(typedBlock)].(object)["text"].(object)["s"] = "Written there."
	h.pages[remote]["threads"] = []any{object{"id": id(60), "at": "0", "comments": []any{
		object{"id": id(61), "deviceName": "Sam", "at": "60000", "body": "Good."}, object{"id": id(62), "deleted": true, "at": "0", "body": "Gone."}}}}
	h.Unlock()

	// The service is down in the middle, twice, and then is back.
	for n, step := range []string{"DELETE pages/" + remote + "/addresses", "GET pages/" + remote} {
		h.Lock()
		h.fail = func(method, path string) int {
			if method+" "+path == step {
				return 503
			}
			return 0
		}
		h.Unlock()
		f.guestAction(t, 110+n, "share.stop", object{}, 409)
		if err := f.try(t, object{"op": "insert", "id": id(32), "type": "paragraph", "text": "No."}); err != pageowner.ErrShared {
			t.Fatal(step, err)
		}
	}
	h.Lock()
	h.fail = func(method, path string) int {
		if method+" "+path == "DELETE pages/"+remote {
			return 503
		}
		return 0
	}
	h.Unlock()
	if first := f.guestAction(t, 119, "share.stop", object{}, 200); first["undeleted"] != true || len(h.pages) != 1 {
		t.Fatal(first)
	}
	h.Lock()
	h.fail = nil
	h.Unlock()
	stopped := f.guestAction(t, 120, "share.stop", object{}, 200)
	if stopped["undeleted"] != nil || stopped["share"].(object)["shared"] != nil || stopped["saved"] != nil || len(h.pages) != 0 {
		t.Fatal(stopped, h.pages)
	}
	blocks := f.blocks(t)
	said := []string{}
	for _, b := range blocks {
		said = append(said, text(b))
	}
	slices.Sort(said)
	if want := []string{"Comments made while this page was shared", "Deleted before.", "Sam, 1970-01-01 00:01 UTC: Good.", "Written there."}; !slices.Equal(said, want) || blocks[id(31)].(object)["deleted"] == nil {
		t.Fatal(said)
	}
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	if v.Content["meta"].(object)["title"] != "New title" {
		t.Fatal(v.Content["meta"])
	}
	must(t, f.try(t, object{"op": "insert", "id": id(32), "type": "paragraph", "text": "Yes."}))
}

func TestAPageWhoseServiceIsGoneOpensAgain(t *testing.T) {
	keep, confirmed := object{"keepLocal": true}, object{"keepLocal": true, "confirmed": true}
	for name, gone := range map[string]func(*fakeShare){
		"no answer":      nil,
		"another folder": func(h *fakeShare) { h.fail = func(string, string) int { return 401 } },
		"no such page":   func(h *fakeShare) { clear(h.pages) },
	} {
		t.Run(name, func(t *testing.T) {
			f, h := sharingFixture(t)
			workspaces, err := shares.Read(f.root)
			must(t, err)
			address := workspaces.List[0].Address
			f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
			if got := f.guestAction(t, 101, "share.stop", confirmed, 409); got["code"] != "COLAB_SHARE_STILL_THERE" {
				t.Fatal(got)
			}
			if gone != nil {
				h.Lock()
				gone(h)
				h.Unlock()
				if got := f.guestAction(t, 102, "share.stop", object{}, 409); got["code"] != "COLAB_SHARE_LOST" {
					t.Fatal(got)
				}
			} else {
				_, err := shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error { w.List[0].Address = "http://127.0.0.1:1"; return nil })
				must(t, err)
				f.guestAction(t, 102, "share.stop", object{}, 503)
			}
			if got := f.guestAction(t, 103, "share.stop", keep, 409); got["code"] != "COLAB_CONFIRMATION_REQUIRED" {
				t.Fatal(got)
			}
			if err := f.try(t, object{"op": "insert", "id": id(32), "type": "paragraph", "text": "No."}); err != pageowner.ErrShared {
				t.Fatal(err)
			}
			known := name == "no such page" // the service itself says so
			if got := f.guestAction(t, 104, "share.stop", confirmed, 200); got["share"].(object)["shared"] != nil || (got["unconfirmed"] == nil) != known {
				t.Fatal(got)
			}
			list, err := shares.Read(f.root)
			must(t, err)
			if len(list.Pages) != 0 || (len(list.Earlier(id(1))) == 0) != known {
				t.Fatal(list)
			}
			must(t, f.try(t, object{"op": "insert", "id": id(32), "type": "paragraph", "text": "Mine."}))
			if text(f.blocks(t)[id(typedBlock)]) != "Start." {
				t.Fatal(f.blocks(t))
			}
			if known {
				f.guestAction(t, 105, "share.stop", object{}, 409)
				return
			}
			// It is shared again, and then the first service answers.
			f.guestAction(t, 105, "share.stop", object{}, map[bool]int{true: 503, false: 409}[gone == nil])
			h.Lock()
			h.fail = nil
			h.Unlock()
			_, err = shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error { w.List[0].Address = address; return nil })
			must(t, err)
			f.guestAction(t, 106, "share.start", object{"workspace": "home"}, 200)
			if got := f.guestAction(t, 107, "share.stop", object{}, 200); got["earlier"] != nil || got["unconfirmed"] != nil || len(h.pages) != 0 || len(h.open) != 0 {
				t.Fatal(got, h.pages, h.open)
			}
			if text(f.blocks(t)[id(32)]) != "Mine." {
				t.Fatal(f.blocks(t))
			}
			f.guestAction(t, 108, "share.stop", object{}, 409)
		})
	}
	t.Run("text at home already", func(t *testing.T) {
		f, h := sharingFixture(t)
		f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
		h.Lock()
		h.fail = func(method, path string) int {
			if method == "DELETE" && !strings.HasSuffix(path, "/addresses") {
				return 500
			}
			return 0
		}
		h.Unlock()
		if got := f.guestAction(t, 101, "share.stop", object{}, 200); got["share"].(object)["shared"] != nil || got["undeleted"] != true {
			t.Fatal(got)
		}
		f.guestAction(t, 102, "share.stop", keep, 409) // it is not shared any more
	})
	// A service that has trouble may still have the page.
	f, h := sharingFixture(t)
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	h.Lock()
	h.fail = func(string, string) int { return 507 }
	h.Unlock()
	if got := f.guestAction(t, 101, "share.stop", confirmed, 409); got["code"] != "COLAB_SHARE_DISK" {
		t.Fatal(got)
	}
}

// A service removes its copy only after this passed.
func TestAPageIsReadBackBeforeItsServiceRemovesIt(t *testing.T) {
	f, _ := sharingFixture(t)
	view, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	blocks := view.Content["blocks"].(object)
	if len(blocks) == 0 {
		t.Fatal("the page has no block")
	}
	home := &shares.Home{}
	meta := view.Content["meta"].(object)
	home.Meta.Title, home.Meta.Icon = str(meta["title"]), meta["icon"]
	must(t, f.readBack(t.Context(), id(1), blocks, true, true, home, nil))
	missing := maps.Clone(blocks)
	missing[id(40)] = object{"type": "paragraph"}
	changed, moved := object{}, object{}
	for key, value := range blocks {
		block := maps.Clone(value.(object))
		block["parent"] = id(41)
		changed[key] = block
		block = maps.Clone(value.(object))
		block["pos"] = block["pos"].(string) + "V"
		moved[key] = block
	}
	for name, written := range map[string]object{"missing": missing, "changed": changed, "moved": moved} {
		for _, placed := range []bool{true, false} {
			err := f.readBack(t.Context(), id(1), written, placed, true, home, nil)
			if name == "moved" && !placed {
				must(t, err)
			} else if !errors.Is(err, errUnfinished) {
				t.Errorf("a block that is %s: %v", name, err)
			}
		}
	}
	home.Files = []shares.File{{ID: id(42)}}
	if err := f.readBack(t.Context(), id(1), blocks, true, true, home, nil); !errors.Is(err, errUnfinished) {
		t.Errorf("a file that is missing: %v", err)
	}
}

func TestAPageStaysReadOnlyUntilAServiceOutOfItsDayGivesItBack(t *testing.T) {
	f, h := sharingFixture(t)
	tab := f.openTab(t, f.dial(t, 4), id(4))
	tab.join(id(200), true)
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	shared := f.guestAction(t, 101, "share.read", object{}, 200)["share"].(object)["shared"].(object)
	address := shared["addresses"].([]any)[0].(object)["id"]
	n := 110
	refuses := func(status int, what string) {
		t.Helper()
		h.Lock()
		h.fail = func(method, path string) int {
			if ending := strings.Contains(path, "/addresses"); method == "DELETE" && what == map[bool]string{true: "end", false: "drop"}[ending] || method == "GET" && path != "pages" && what == "fetch" {
				return status
			}
			return 0
		}
		h.Unlock()
		n++
		if what == "end" {
			if got := f.guestAction(t, n, "share.end", object{"address": address}, 503)["code"]; got != "COLAB_SHARE_UNREACHABLE" {
				t.Fatal("ending an address:", got)
			}
			n++
		}
		if got := f.guestAction(t, n, "share.stop", object{}, 503)["code"]; got != "COLAB_SHARE_UNREACHABLE" {
			t.Fatal(what, status, got)
		}
		list, err := shares.Read(f.root)
		must(t, err)
		if len(list.Pages) != 1 {
			t.Fatal("the page counts as home", what, status)
		}
		if what == "end" && len(list.Pages[0].Addresses) == 0 {
			t.Fatal("an address that may still open is gone from the list")
		}
		tab.send(typed("Too early. "))
		if got := tab.next("page-refused"); got["code"] != "COLAB_SHARED" {
			t.Fatal(got)
		}
	}
	for _, what := range []string{"end", "fetch"} {
		for _, status := range []int{429, 530} {
			refuses(status, what)
		}
	}
	// All is home and nobody can change it there, so the page here is open. Only
	// the copy is left.
	for i, status := range []int{429, 530} {
		h.Lock()
		h.fail = func(method, path string) int {
			if method == "DELETE" && !strings.Contains(path, "/addresses") {
				return status
			}
			return 0
		}
		h.Unlock()
		if got := f.guestAction(t, 180+i, "share.stop", object{}, 200); got["undeleted"] != true || got["unconfirmed"] != nil {
			t.Fatal(got)
		}
		list, err := shares.Read(f.root)
		must(t, err)
		if left := list.Earlier(id(1)); len(list.Pages) != 0 || len(left) != 1 || left[0].State != shares.AtHome {
			t.Fatal(list)
		}
		must(t, f.try(t, object{"op": "insert", "id": id(60 + i), "type": "paragraph", "text": "Mine again."}))
	}
	h.Lock()
	h.fail = nil
	h.Unlock()
	if got := f.guestAction(t, 190, "share.stop", object{}, 200); got["undeleted"] != nil || got["earlier"] != true {
		t.Fatal(got)
	}
	if list, err := shares.Read(f.root); err != nil || len(list.Earlier(id(1))) != 0 || len(h.pages) != 0 {
		t.Fatal("not deleted the next day", list, err)
	}
	if got := text(f.blocks(t)[id(typedBlock)]); got != "Start." {
		t.Fatal(got)
	}
}

// What comes home is compared with what was sent, besides the blocks too.
func TestAPageComesHomeOnlyWhole(t *testing.T) {
	f, attach := withFiles(t)
	h := sharesWith(t, f)
	old := attach("plan.png", []byte("old"))
	f.command(t, object{"op": "insert", "id": id(12), "type": "image", "props": object{"images": []any{object{"src": "colab-attachment:" + old, "alt": "Old"}}}})
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	h.addThere(t, id(12), old, []byte("something else")) // under the ID of a file that is here
	f.guestAction(t, 101, "share.stop", object{}, 200)
	if got := f.pictureIn(t, id(1), id(12)); string(got) != "something else" {
		t.Fatalf("%q", got)
	}
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	meta := v.Content["meta"].(object)
	for name, change := range map[string]func(*shares.Home){
		"title": func(h *shares.Home) { h.Meta.Title += "?" },
		"icon":  func(h *shares.Home) { h.Meta.Icon = "🌵" },
	} {
		home := &shares.Home{}
		home.Meta.Title, home.Meta.Icon = str(meta["title"]), meta["icon"]
		must(t, f.readBack(t.Context(), id(1), nil, true, true, home, nil))
		change(home)
		if err := f.readBack(t.Context(), id(1), nil, true, true, home, nil); !errors.Is(err, errUnfinished) {
			t.Errorf("another %s: %v", name, err)
		}
		must(t, f.readBack(t.Context(), id(1), nil, true, false, home, nil)) // renamed since an earlier try
	}
	for _, content := range []string{"something else", "new", "old"} { // "new" is as long as what is here
		home := &shares.Home{Files: []shares.File{{ID: old, Name: "plan.png", Bytes: uint64(len(content)), SHA256: shares.HashOf([]byte(content))}}}
		home.Meta.Title, home.Meta.Icon = str(meta["title"]), meta["icon"]
		if err := f.readBack(t.Context(), id(1), nil, true, true, home, nil); errors.Is(err, errUnfinished) == (content == "old") {
			t.Errorf("%q: %v", content, err)
		}
	}
}

// Its addresses have ended and the service does not answer: the page opens, and
// the copy stays on the list until the service has deleted it.
func TestAClosedCopyStaysOnTheListUntilItIsDeleted(t *testing.T) {
	f, h := sharingFixture(t)
	fail := func(how func(method, path string) int) {
		h.Lock()
		defer h.Unlock()
		h.fail = how
	}
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	fail(func(method, path string) int {
		if method == "GET" && path != "pages" {
			return 530
		}
		return 0
	})
	f.guestAction(t, 101, "share.stop", object{}, 503)
	fail(func(string, string) int { return 530 })
	if got := f.guestAction(t, 102, "share.stop", object{"keepLocal": true, "confirmed": true}, 200); got["undeleted"] != true || got["unconfirmed"] != nil || got["share"].(object)["shared"] != nil {
		t.Fatal(got)
	}
	must(t, f.try(t, object{"op": "insert", "id": id(32), "type": "paragraph", "text": "Mine."}))
	list, err := shares.Read(f.root)
	must(t, err)
	if left := list.Earlier(id(1)); len(left) != 1 || left[0].State != shares.AtHome || len(h.pages) != 1 {
		t.Fatal(list, len(h.pages))
	}

	// Beside it is one that may still be open. Both are said.
	_, err = shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error {
		w.Leave(shares.Page{ID: id(1), Workspace: "home", Remote: id(90), State: shares.Shared})
		return nil
	})
	must(t, err)
	if got := f.guestAction(t, 103, "share.stop", object{}, 200); got["undeleted"] != true || got["unconfirmed"] != true {
		t.Fatal(got)
	}
	// Giving up one more says both as well.
	must(t, f.keep(t.Context(), shares.Page{ID: id(1), Workspace: "home", Remote: id(91), State: shares.Shared}))
	if got := f.guestAction(t, 106, "share.stop", object{"keepLocal": true, "confirmed": true}, 200); got["undeleted"] != true || got["unconfirmed"] != true {
		t.Fatal(got)
	}
	fail(nil)
	if got := f.guestAction(t, 104, "share.stop", object{}, 200); got["earlier"] != true || got["undeleted"] != nil || got["unconfirmed"] != nil || len(h.pages) != 0 {
		t.Fatal(got, len(h.pages))
	}
	f.guestAction(t, 105, "share.stop", object{}, 409)
}

func TestAPageDoesNotStartInARemovedWorkspace(t *testing.T) {
	f, _ := sharingFixture(t)
	_, err := shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error { return w.Remove("home") })
	must(t, err)
	if err := f.keep(t.Context(), shares.Page{ID: id(1), Workspace: "home", State: shares.Starting}); !errors.Is(err, shares.ErrNoWorkspace) {
		t.Fatal(err)
	}
}

// A build that knew no state of a page shared it, or had it home already and
// kept it closed until the copy was deleted.
func TestAPageSharedByAnEarlierBuildComesHome(t *testing.T) {
	for _, state := range []string{shares.Shared, shares.AtHome} {
		f := typedFixture(t)
		s := startShare(t, newShareFolder(t))
		_, err := shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error {
			return w.Add(shares.Workspace{Name: "home", Address: s.base, Key: s.ownerKey})
		})
		must(t, err)
		f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
		db, err := sql.Open("sqlite", filepath.Join(s.dir, "colab", "pages.db")+"?_pragma=busy_timeout(5000)")
		must(t, err)
		gone, err := db.ExecContext(t.Context(), "DELETE FROM standing")
		must(t, err)
		must(t, db.Close())
		if n, err := gone.RowsAffected(); err != nil || n != 1 {
			t.Fatal(n, err)
		}
		_, err = shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error {
			w.Pages[0].State = state
			return nil
		})
		must(t, err)
		if got := f.guestAction(t, 101, "share.stop", object{}, 200); got["undeleted"] != nil || got["unconfirmed"] != nil {
			t.Fatal(state, got)
		}
		list, err := shares.Read(f.root)
		must(t, err)
		if there := must2(s.pages.List(t.Context()))(t); len(there) != 0 || len(list.Pages) != 0 || len(list.Earlier(id(1))) != 0 {
			t.Fatal(state, there, list)
		}
		must(t, f.try(t, object{"op": "insert", "id": id(60), "type": "paragraph", "text": "Mine again."}))
	}
}

// A start that was cut off, as by a kill, goes on with the same page there.
func TestAStartThatWasCutOffGoesOn(t *testing.T) {
	f, h := sharingFixture(t)
	p := shares.Page{ID: id(1), Workspace: "home", Remote: id(90), State: shares.Starting, Addresses: []shares.Address{shares.NewAddress(shares.Browser, true, "")}}
	must(t, f.keep(t.Context(), p))
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	now, _, err := f.sharedPage(id(1))
	must(t, err)
	if now.State != shares.Shared || now.Remote != p.Remote || len(h.pages) != 1 {
		t.Fatal(now, len(h.pages))
	}
	f.guestAction(t, 101, "share.start", object{"workspace": "home"}, 409)
}

func TestAnOpenTabCannotTypeIntoASharedPage(t *testing.T) {
	f, _ := sharingFixture(t)
	tab := f.openTab(t, f.dial(t, 4), id(4))
	tab.join(id(200), true)
	tab.send(typed("One. "))
	tab.next("page-changed")
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	tab.send(typed("Two. "))
	if got := tab.next("page-refused"); got["code"] != "COLAB_SHARED" {
		t.Fatal(got)
	}
	list, err := shares.Read(f.root)
	must(t, err)
	if len(list.Pages) != 1 || text(f.blocks(t)[id(typedBlock)]) != "One. Start." {
		t.Fatal(list.Pages, f.blocks(t))
	}
}

func TestAShareThatFailsLeavesThePageAsItWas(t *testing.T) {
	f, h := sharingFixture(t)
	f.guestAction(t, 100, "share.start", object{"workspace": "wrok"}, 404)
	h.fail = func(method, path string) int {
		if makesAPage(method, path) {
			return 503
		}
		return 0
	}
	f.guestAction(t, 101, "share.start", object{"workspace": "home"}, 409)
	must(t, f.try(t, object{"op": "insert", "id": id(32), "type": "paragraph", "text": "Still mine."}))

	// The answer is lost and nothing can be taken back: it is said, and stopping
	// clears it up.
	h.Lock()
	h.fail = func(method, path string) int {
		if path != "pages" {
			return 503
		}
		return 0
	}
	h.Unlock()
	f.guestAction(t, 102, "share.start", object{"workspace": "home"}, 409)
	if shared := f.guestAction(t, 103, "share.read", object{}, 200)["share"].(object)["shared"].(object); len(shared["addresses"].([]any)) != 0 {
		t.Fatal(shared)
	}
	h.Lock()
	h.fail = nil
	h.Unlock()
	f.guestAction(t, 104, "share.stop", object{}, 200)
	must(t, f.try(t, object{"op": "insert", "id": id(33), "type": "paragraph", "text": "Mine again."}))
}

func TestMoreTextThanOneChangeHoldsComesHome(t *testing.T) {
	f, h := sharingFixture(t)
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	h.Lock()
	for _, p := range h.pages {
		blocks := p["blocks"].(object)
		for n := range 10 {
			b := maps.Clone(blocks[id(typedBlock)].(object))
			b["pos"], b["text"] = fmt.Sprintf("a%05d5", n), object{"s": strings.Repeat("x", 60<<10), "marks": []any{}}
			blocks[id(1000+n)] = b
		}
	}
	h.Unlock()
	if stopped := f.guestAction(t, 101, "share.stop", object{}, 200); stopped["saved"] != nil {
		t.Fatal(stopped)
	}
	if n := len(text(f.blocks(t)[id(1009)])); n != 60<<10 {
		t.Fatal(n)
	}
}

func TestABuildThatSharesSaysSo(t *testing.T) {
	f := typedFixture(t)
	if raw := f.request(t, "GET", "/api/serve-release", nil, device(t, 4), 200); !strings.Contains(string(raw), `"sharing":true`) {
		t.Fatal(string(raw))
	}
}

func TestEveryCommentOfASharedPageComesHome(t *testing.T) {
	f, s := typedFixture(t), startShare(t, newShareFolder(t))
	_, err := shares.Change(t.Context(), f.root, func(w *shares.Workspaces) error {
		return w.Add(shares.Workspace{Name: "home", Address: s.base, Key: s.ownerKey})
	})
	must(t, err)
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	p, _, err := f.sharedPage(id(1))
	must(t, err)
	visitor := func(person int) *guestTab {
		g := &guestTab{t: t, c: s.dial(p.Remote), pending: map[string][]json.RawMessage{}}
		g.put(object{"type": "open", "secret": p.Addresses[0].Secret, "person": id(person)})
		g.joinAs(id(person + 20))
		return g
	}
	say := func(g *guestTab, name string, n int, c page.GuestComment, code any) {
		t.Helper()
		g.put(object{"type": "comment", "operation": id(n), "name": name, "comment": c})
		var answer object
		if g.next("commented", &answer); answer["code"] != code {
			t.Fatal(name, answer)
		}
	}
	first, second, third := visitor(sam), visitor(kim), visitor(63)
	say(first, "Sam", 90, page.GuestComment{Block: id(typedBlock), Body: "Why?"}, nil)
	var got struct{ Threads []page.Thread }
	for len(got.Threads) == 0 {
		second.next("threads", &got)
	}
	reply := page.GuestComment{Thread: &page.Reference{Writer: got.Threads[0].Writer, Id: got.Threads[0].Id}, Body: "Because."}
	another := page.GuestComment{Block: id(typedBlock), Body: "Another."}
	say(second, "Kim", 90, reply, "COLAB_INVALID") // the ID is taken
	say(third, "Lee", 90, another, "COLAB_INVALID")
	say(second, "Kim", 91, reply, nil)
	say(third, "Lee", 92, another, nil)

	if stopped := f.guestAction(t, 101, "share.stop", object{}, 200); stopped["share"].(object)["shared"] != nil || stopped["saved"] != nil || stopped["comments"] != nil {
		t.Fatal(stopped)
	}
	said := strings.Join(f.lists(t, id(1)), "\n")
	for _, want := range []string{"Start.", ": Why?", ": Because.", ": Another."} {
		if strings.Count(said, want) != 1 {
			t.Errorf("%q in %q", want, said)
		}
	}
}

// The service can hold addresses open that are not known here, as after a start
// from a backup. The list shows them, and each can be ended by itself.
func TestTheListOfASharedPageShowsEveryOpenAddress(t *testing.T) {
	f, h := sharingFixture(t)
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	f.guestAction(t, 101, "share.address", object{"right": "view", "client": "mcp", "name": "Reader"}, 200)
	list, err := shares.Read(f.root)
	must(t, err)
	p := list.Pages[0]
	first, added := p.Addresses[0].ID, p.Addresses[1].ID
	h.Lock()
	before := slices.Clone(h.open[p.Remote])
	h.open[id(70)] = []object{{"id": id(71), "edit": true, "kind": "browser", "name": ""}} // of another page
	h.Unlock()
	f.guestAction(t, 102, "share.end", object{"address": added}, 200)
	h.Lock()
	h.open[p.Remote] = before
	h.pages[id(70)] = object{}
	h.Unlock()
	shown := func(answer object) []any {
		return answer["share"].(object)["shared"].(object)["addresses"].([]any)
	}
	ended := object{"id": added, "right": "view", "client": "mcp", "name": "Reader"}
	if got := shown(f.guestAction(t, 103, "share.read", object{}, 200)); len(got) != 2 || got[0].(object)["id"] != first || !maps.Equal(got[1].(object), ended) {
		t.Fatal(got)
	}
	f.guestAction(t, 104, "share.copy", object{"address": added}, 404) // only its hash is kept
	h.Lock()
	h.fail = func(string, string) int { return 503 }
	h.Unlock()
	if got := f.guestAction(t, 108, "share.read", object{}, 200)["share"].(object)["shared"].(object); got["reachable"] != false {
		t.Fatal(got) // what is known here is not the whole list
	}
	f.guestAction(t, 109, "share.end", object{"address": added}, 409)
	h.Lock()
	h.fail = nil
	h.Unlock()
	f.guestAction(t, 105, "share.end", object{"address": id(71)}, 404)
	if got := shown(f.guestAction(t, 106, "share.end", object{"address": added}, 200)); len(got) != 1 || got[0].(object)["id"] != first {
		t.Fatal(got)
	}
	f.guestAction(t, 107, "share.end", object{"address": added}, 404)
	h.Lock()
	defer h.Unlock()
	if len(h.open[p.Remote]) != 1 || len(h.open[id(70)]) != 1 {
		t.Fatal(h.open)
	}
}

// Only another setup of the service helps here, so the refusal has its own text.
func TestAPageOfAnEarlierLayoutIsNamed(t *testing.T) {
	var told codedError
	if err := sharingRefusal(&shares.Refused{Status: 409, Code: "SHARE_OLD_LAYOUT"}); !errors.As(err, &told) || told.code != "COLAB_SHARE_OLD_LAYOUT" {
		t.Fatal(err)
	}
}
