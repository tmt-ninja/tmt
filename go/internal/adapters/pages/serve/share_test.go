package serve

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"mime/multipart"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/sharepage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"github.com/tmt-ninja/tmt/go/internal/sys"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

const (
	sharedPageID, otherSharedPage = 1, 2
	pictureID                     = 40
	editLink, viewLink, mcpLink   = 51, 52, 53
	sam, kim                      = 61, 62
)

// picture is a small PNG header with a mark to find.
var picture = append([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00"), "find this picture"...)

// diesWithAFile, added to a service's folder, names what makes its process die
// as soon as a file is stored.
const diesWithAFile = ".dies"

type lastFile struct{ sharepage.Files }

func (f lastFile) Put(id string, sealed []byte) error {
	if err := f.Files.Put(id, sealed); err != nil {
		return err
	}
	self, err := os.FindProcess(os.Getpid())
	if err == nil {
		err = self.Kill()
	}
	if err != nil {
		return err
	}
	select {} // the signal may take a moment
}

func shareUntilKilled(dir string, listener func(net.Listener) net.Listener) int {
	exe, err := os.Executable()
	if err == nil {
		var h *ShareService
		app, e := testApp()
		if err = e; err == nil {
			if h, err = OpenShare(context.Background(), dir, exe, 0, app); err == nil {
				if _, e := os.Stat(dir + diesWithAFile); e == nil {
					h.pages.Files = lastFile{h.pages.Files}
				}
				h.listener = listener(h.listener)
				fmt.Println(h.Address())
				err = h.Run(context.Background())
			}
		}
	}
	fmt.Fprintln(os.Stderr, "share service ended:", err)
	return 1
}

// sharer is whoever shares, and everybody they gave an address.
type sharer struct {
	t        *testing.T
	dir      string
	base     string
	ownerKey string
	receipt  string // of the last publishForm
}

type runningShare struct {
	*ShareService
	*sharer
	stop func()
}

func newShareFolder(t *testing.T) string { return filepath.Join(t.TempDir(), "share") }

func (s *sharer) at(base string) {
	s.t.Helper()
	key, err := os.ReadFile(filepath.Join(s.dir, "colab", shareKeyName))
	must(s.t, err)
	s.base, s.ownerKey = base, string(key)
}

func startShare(t *testing.T, dir string) *runningShare {
	t.Helper()
	return startShareOn(t, dir, func(l net.Listener) net.Listener { return l })
}

func startShareOn(t *testing.T, dir string, listener func(net.Listener) net.Listener) *runningShare {
	t.Helper()
	exe, err := os.Executable()
	must(t, err)
	app, err := testApp()
	must(t, err)
	h, err := OpenShare(t.Context(), dir, exe, 0, app)
	must(t, err)
	h.listener = listener(h.listener)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	time.AfterFunc(0, func() { done <- h.Run(ctx) })
	out := &runningShare{ShareService: h, sharer: &sharer{t: t, dir: dir}}
	out.at(h.Address())
	out.stop = sync.OnceFunc(func() { cancel(); must(t, <-done) })
	t.Cleanup(out.stop)
	return out
}

func linkSecret(n int) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "secret %d", n))
	return encode(sum[:])
}

func givenLink(n int, edit bool, kind, name string) sharepage.GivenAddress {
	raw, _ := colabmodel.Binary(linkSecret(n), 32)
	hash := sha256.Sum256(raw)
	return sharepage.GivenAddress{ID: id(n), Hash: encode(hash[:]), Edit: edit, Kind: kind, Name: name}
}

func (s *sharer) ask(method, path, secret string, body io.Reader, more http.Header) (int, []byte) {
	s.t.Helper()
	r, err := http.NewRequestWithContext(s.t.Context(), method, s.base+path, body)
	must(s.t, err)
	maps.Copy(r.Header, more)
	if secret != "" {
		r.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := http.DefaultClient.Do(r)
	must(s.t, err)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	must(s.t, err)
	return resp.StatusCode, raw
}

func (s *sharer) owner(method, path string, body any, want int) []byte {
	s.t.Helper()
	var in io.Reader
	if body != nil {
		in = bytes.NewReader(wire(s.t, body))
	}
	code, raw := s.ask(method, "/owner/"+path, s.ownerKey, in, nil)
	if code != want {
		s.t.Fatalf("%s %s: %d %s", method, path, code, raw)
	}
	return raw
}

// blocksOf are the stored blocks that these operations make.
func blocksOf(t *testing.T, ops ...any) object {
	t.Helper()
	r, err := colabschema.ApplyChange(colabschema.PageState{Meta: object{"title": "Plan", "pageType": "blocks"}, Blocks: object{}}, nil,
		[]colabschema.PageOp{{Edit: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": ops}}}}, object{"writerId": id(99), "timeMs": json.Number("1")})
	must(t, err)
	return r.Page.Blocks
}

func planBlocks(t *testing.T) object {
	t.Helper()
	// An edit can name only a file that its page has; a page to publish brings it.
	const elsewhere = "https://example.com/plan.png"
	blocks := blocksOf(t, object{"op": "insert", "id": id(typedBlock), "type": "paragraph", "text": "Start."},
		object{"op": "insert", "id": id(41), "type": "image", "props": object{"variant": "file", "files": []any{object{"name": "plan.png", "href": elsewhere}}}})
	var out object
	must(t, json.Unmarshal(bytes.ReplaceAll(wire(t, blocks), []byte(elsewhere), []byte("colab-attachment:"+id(pictureID))), &out))
	return out
}

func (s *sharer) publishForm(page object, files map[string][]byte) (io.Reader, http.Header) {
	s.t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	names := slices.Sorted(maps.Keys(files))
	page = maps.Clone(page)
	if len(names) > 0 {
		list := []givenFile{}
		for _, file := range names {
			list = append(list, givenFile{file, "plan.png", len(files[file]), hashOf(files[file])})
		}
		page["files"] = list
	}
	raw := wire(s.t, page)
	s.receipt = hashOf(raw)
	must(s.t, form.WriteField("page", string(raw)))
	for _, file := range names {
		data := files[file]
		part, err := form.CreateFormFile(file, "plan.png")
		must(s.t, err)
		_, err = part.Write(data)
		must(s.t, err)
	}
	must(s.t, form.Close())
	return &body, http.Header{"Content-Type": {form.FormDataContentType()}}
}

func hashOf(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// stage notes the page of the last publishForm.
func (s *sharer) stage(n int) (int, []byte) {
	s.t.Helper()
	return s.ask("POST", "/owner/pages/"+id(n)+"/stage", s.ownerKey, bytes.NewReader(wire(s.t, object{"receipt": s.receipt})), nil)
}

func (s *sharer) post(n int, page object, files map[string][]byte) (int, []byte) {
	s.t.Helper()
	body, header := s.publishForm(page, files)
	if code, raw := s.stage(n); code != 200 {
		return code, raw
	}
	return s.ask("POST", "/owner/pages/"+id(n), s.ownerKey, body, header)
}

// sharePlan publishes a page with a picture and three addresses.
func (s *sharer) sharePlan() {
	s.t.Helper()
	code, raw := s.post(sharedPageID, object{"title": "Plan", "blocks": planBlocks(s.t),
		"addresses": []sharepage.GivenAddress{givenLink(editLink, true, "browser", ""), givenLink(viewLink, false, "browser", ""), givenLink(mcpLink, true, "mcp", "Robin")}},
		map[string][]byte{id(pictureID): picture})
	if code != 204 {
		s.t.Fatal(code, string(raw))
	}
}

func (s *sharer) dialPage(n int) *websocket.Conn {
	s.t.Helper()
	return s.dial(id(n))
}

func (s *sharer) dial(page string) *websocket.Conn {
	s.t.Helper()
	ctx, cancel := context.WithTimeout(s.t.Context(), receiveWait)
	defer cancel()
	c, _, err := websocket.Dial(ctx, strings.Replace(s.base, "http", "ws", 1)+"/api/guest/"+page, &websocket.DialOptions{Subprotocols: []string{guestProtocol}})
	must(s.t, err)
	c.SetReadLimit(1 << 20)
	s.t.Cleanup(func() { c.CloseNow() })
	return c
}

// tab opens the page in a browser of somebody who has a link.
func (s *sharer) tab(link, person int) *guestTab {
	s.t.Helper()
	g := &guestTab{t: s.t, c: s.dialPage(sharedPageID), pending: map[string][]json.RawMessage{}}
	g.put(object{"type": "open", "secret": linkSecret(link), "person": id(person)})
	return g
}

func (g *guestTab) joinAs(writer string) pageJoined {
	g.t.Helper()
	g.put(object{"type": "page-join", "writer": writer, "fresh": writer != ""})
	var j pageJoined
	g.next("page-joined", &j)
	g.writer, g.revision, g.number = writer, j.Revision, j.Last
	return j
}

func blockText(blocks object, n int) string {
	block, _ := blocks[id(n)].(object)
	raw, _ := json.Marshal(block["text"])
	return string(raw)
}

func (s *sharer) read(want int) (out struct {
	Meta, Blocks object
	Threads      []page.Thread
	Files        []object
}) {
	s.t.Helper()
	raw := s.owner("GET", "pages/"+id(sharedPageID), nil, want)
	if want == 200 {
		must(s.t, json.Unmarshal(raw, &out))
	}
	return out
}

func TestTwoBrowsersAndAnAgentUseASharedPage(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	first, second := s.tab(editLink, sam), s.tab(editLink, kim)
	a, b := first.joinAs(id(81)), second.joinAs(id(82))
	if a.Page.Meta["title"] != "Plan" || a.Revision != b.Revision || !strings.Contains(blockText(a.Page.Blocks, typedBlock), "Start.") {
		t.Fatalf("%+v", a.Page)
	}
	first.send(typed("Sam. "))
	first.changed()
	if got := second.changed(); got.Writer != id(81) {
		t.Fatalf("%+v", got)
	}

	visit := s.pages.Visit(must2(s.addresses().OpenAddress(t.Context(), id(mcpLink)))(t))
	read, err := visit.Read(t.Context())
	must(t, err)
	revision, _, err := visit.Edit(t.Context(), read.Revision, insert(object{"id": id(33), "type": "paragraph", "text": "From an agent."}).Edit)
	must(t, err)
	if got := second.changed(); got.Revision != revision || got.Ops[0].ID != id(33) {
		t.Fatalf("%+v", got)
	}
	must(t, visit.Comment(t.Context(), id(91), pageops.Written{Block: id(33), Text: "I added this."}))
	if read, err = visit.Read(t.Context()); err != nil || len(read.Threads) != 1 || read.Threads[0].Comments[0].Author != "Robin" || read.Threads[0].Comments[0].Text != "I added this." {
		t.Fatalf("%+v %v", read, err)
	}

	page := s.read(200)
	if text := blockText(page.Blocks, typedBlock); !strings.Contains(text, "Sam. Start.") {
		t.Fatal(text)
	}
	if len(page.Files) != 1 || page.Files[0]["name"] != "plan.png" || page.Files[0]["bytes"] != float64(len(picture)) {
		t.Fatalf("%+v", page.Files)
	}
}

func must2[T any](v T, err error) func(testing.TB) T {
	return func(t testing.TB) T { t.Helper(); must(t, err); return v }
}

func TestAPictureGoesToWhoeverHasTheAddress(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	file := "/api/guest/" + id(sharedPageID) + "/files/" + id(pictureID)
	for _, link := range []int{editLink, viewLink} {
		if code, raw := s.ask("GET", file, linkSecret(link), nil, nil); code != 200 || !bytes.Equal(raw, picture) {
			t.Fatal(link, code, len(raw))
		}
	}
	if code, raw := s.ask("GET", "/owner/pages/"+id(sharedPageID)+"/files/"+id(pictureID), s.ownerKey, nil, nil); code != 200 || !bytes.Equal(raw, picture) {
		t.Fatal(code)
	}
	for _, secret := range []string{"", linkSecret(9), linkSecret(mcpLink), s.ownerKey} {
		if code, _ := s.ask("GET", file, secret, nil, nil); code != 401 {
			t.Fatal(code)
		}
	}
	if code, _ := s.ask("GET", "/api/guest/"+id(sharedPageID)+"/files/"+id(39), linkSecret(editLink), nil, nil); code != 404 {
		t.Fatal(code)
	}
	must(t, filepath.WalkDir(s.dir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if info.Mode().Perm()&0o077 != 0 {
			t.Errorf("%s is open to others: %v", path, info.Mode())
		}
		if d.IsDir() {
			return nil
		}
		raw, err := os.ReadFile(path)
		if bytes.Contains(raw, []byte("find this picture")) || bytes.Contains(raw, []byte("Start.")) || bytes.Contains(raw, []byte(linkSecret(editLink))) {
			t.Errorf("%s holds what is secret as it is", path)
		}
		return err
	}))
}

func TestALinkToViewWritesNothing(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	if code, raw := s.ask("GET", "/api/guest/"+id(sharedPageID), linkSecret(viewLink), nil, nil); code != 200 || string(raw) != `{"right":"view"}` {
		t.Fatal(code, string(raw))
	}
	viewer := s.tab(viewLink, sam)
	if j := viewer.joinAs(""); j.Page == nil || j.Page.Meta["title"] != "Plan" {
		t.Fatalf("%+v", j)
	}
	editor := s.tab(editLink, kim)
	editor.joinAs(id(81))
	editor.send(typed("Seen. "))
	if got := viewer.changed(); got.Writer != id(81) {
		t.Fatalf("%+v", got)
	}
	viewer.send(typed("Not mine. "))
	viewer.closed()
	for _, frame := range []object{
		{"type": "comment", "operation": id(90), "name": "Sam", "comment": page.GuestComment{Block: id(typedBlock), Body: "No."}},
		{"type": "page-join", "writer": id(83), "fresh": true},
		{"type": "page-change", "change": colabschema.PageChange{Number: 1, Base: 1, Ops: []colabschema.PageOp{typed("x")}}},
	} {
		tab := s.tab(viewLink, sam)
		tab.put(frame)
		tab.closed()
	}
	raw, _ := colabmodel.Binary(linkSecret(viewLink), 32)
	a, err := s.addresses().FindAddress(t.Context(), id(sharedPageID), sha256.Sum256(raw), "browser")
	must(t, err)
	visit := s.pages.Visit(a)
	if _, _, err := visit.Edit(t.Context(), 1, insert(object{"id": id(36), "type": "paragraph", "text": "x"}).Edit); !errors.Is(err, pageops.ErrViewOnly) {
		t.Fatal(err)
	}
	if err := visit.Comment(t.Context(), id(92), pageops.Written{Block: id(typedBlock), Text: "x"}); !errors.Is(err, pageops.ErrViewOnly) {
		t.Fatal(err)
	}
	after := s.read(200)
	if text := blockText(after.Blocks, typedBlock); !strings.Contains(text, `Seen. Start.`) || strings.Contains(text, "mine") || len(after.Threads) != 0 {
		t.Fatal(text, after.Threads)
	}
}

func TestCommentsBelongToAPersonAtAnAddress(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	say := func(g *guestTab, operation int, name string, c page.GuestComment) object {
		t.Helper()
		g.put(object{"type": "comment", "operation": id(operation), "name": name, "comment": c})
		var answer object
		g.next("commented", &answer)
		return answer
	}
	threads := func(g *guestTab, ready func([]page.Thread) bool) (string, []page.Thread) {
		t.Helper()
		for {
			var got struct {
				Writer  string
				Threads []page.Thread
			}
			g.next("threads", &got)
			if ready(got.Threads) {
				return got.Writer, got.Threads
			}
		}
	}
	one := func(l []page.Thread) bool { return len(l) == 1 }
	first, second, viewer := s.tab(editLink, sam), s.tab(editLink, kim), s.tab(viewLink, sam)
	first.joinAs(id(81))
	second.joinAs(id(82))
	viewer.joinAs("")
	comment := page.GuestComment{Block: id(typedBlock), Body: "Why?"}
	for i, name := range []string{"", " ", "Sam\nKim", strings.Repeat("x", sharepage.NameLength+1)} {
		if answer := say(first, 94+i, name, comment); answer["code"] != "COLAB_INVALID" {
			t.Fatal(name, answer)
		}
	}
	for range 2 { // the first answer may be lost
		if answer := say(first, 90, "Sam", comment); answer["code"] != nil {
			t.Fatal(answer)
		}
	}
	writer, mine := threads(first, one)
	if !mine[0].Own || !mine[0].Comments[0].Own || mine[0].Comments[0].DeviceName != "Sam" || len(mine[0].Comments) != 1 {
		t.Fatalf("%+v", mine)
	}
	for _, g := range []*guestTab{second, viewer} {
		other, theirs := threads(g, one)
		if theirs[0].Own || theirs[0].Comments[0].Own || other == writer {
			t.Fatalf("%+v", theirs)
		}
	}
	change := page.GuestComment{Message: mine[0].Comments[0].Id, Revision: "1", Body: "Changed."}
	if answer := say(second, 91, "Kim", change); answer["code"] != "COLAB_INVALID" {
		t.Fatal(answer)
	}
	if answer := say(first, 92, "Sam", change); answer["code"] != nil {
		t.Fatal(answer)
	}
	if _, again := threads(s.tabJoined(editLink, sam, 84), one); !again[0].Own || again[0].Comments[0].Body != "Changed." {
		t.Fatalf("%+v", again) // the same browser later
	}
}

func TestAGuestGetsTheCommentsOfWhatThePageShows(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	comments := func(who string, g *guestTab, want int) {
		t.Helper()
		var got struct{ Threads []page.Thread }
		for g.next("threads", &got); len(got.Threads) != want; g.next("threads", &got) {
			if want == 0 && who != "open" {
				t.Fatalf("%s: %+v", who, got.Threads)
			}
		}
	}
	first, viewer := s.tabJoined(editLink, sam, 81), s.tab(viewLink, kim)
	viewer.joinAs("")
	first.put(object{"type": "comment", "operation": id(90), "name": "Sam", "comment": page.GuestComment{Block: id(typedBlock), Body: "Why?"}})
	var answer object
	first.next("commented", &answer)
	comments("open", first, 1)
	comments("open", viewer, 1)
	edit := func(op string) {
		first.send(colabschema.PageOp{Edit: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{object{"op": op, "id": id(typedBlock)}}}}})
		first.changed()
		viewer.changed()
	}
	edit("delete")
	comments("open", first, 0)
	comments("open", viewer, 0)
	later := s.tab(viewLink, kim)
	later.joinAs("")
	comments("later", later, 0)
	if n := len(s.read(200).Threads); n != 1 {
		t.Fatal("whoever shared the page gets every comment, not", n)
	}
	edit("restore")
	for _, g := range []*guestTab{first, viewer, later} {
		comments("open", g, 1)
	}
}

// What a visitor deleted comes back for their own browser alone, although all
// visitors of one link are one member. What tells them apart is their browser's
// secret, so nobody else ever gets it.
func TestOnlyWhoDeletedABlockAtALinkBringsItBack(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	edit := func(op string) colabschema.PageOp {
		return colabschema.PageOp{Edit: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{object{"op": op, "id": id(typedBlock)}}}}}
	}
	refused := func(g *guestTab, op string) {
		t.Helper()
		g.send(edit(op))
		var got struct{ Code string }
		if g.next("page-refused", &got); got.Code != "COLAB_GUEST" {
			t.Fatal(got)
		}
	}
	first, second := s.tabJoined(editLink, sam, 81), s.tab(editLink, kim)
	var heard [][]byte
	second.heard = func(raw []byte) { heard = append(heard, raw) }
	second.joinAs(id(82))
	first.put(object{"type": "comment", "operation": id(90), "name": "Sam", "comment": page.GuestComment{Block: id(typedBlock), Body: "Why?"}})
	var answer object
	first.next("commented", &answer)
	first.send(edit("delete"))
	first.changed()
	second.changed()
	refused(second, "restore")

	for i, person := range []any{"", nil, "61", strings.ToUpper(id(kim)) + " ", id(sam) + "0"} {
		wrong := &guestTab{t: t, c: s.dialPage(sharedPageID), pending: map[string][]json.RawMessage{}}
		open := object{"type": "open", "secret": linkSecret(editLink)}
		if person != nil {
			open["person"] = person
		}
		wrong.put(open)
		if _, raw, err := wrong.read(); err == nil {
			t.Fatal(i, string(raw)) // no identity, no page
		}
	}

	again := s.tabJoined(editLink, sam, 84) // the same browser after a reload
	again.send(edit("restore"))
	again.changed()
	second.changed()
	for !bytes.Contains(bytes.Join(heard, nil), []byte("Why?")) { // comments come beside the changes, in no order with them
		second.next("threads", &object{})
	}
	owner := s.owner("GET", "pages/"+id(sharedPageID), nil, 200)
	log.SetOutput(os.Stderr) // nothing writes to logged any more
	for _, raw := range append(heard, owner, logged.Bytes()) {
		if bytes.Contains(raw, []byte(id(sam))) {
			t.Fatalf("a visitor's secret is in %s", raw)
		}
	}
	if len(heard) < 4 {
		t.Fatalf("the other visitor heard only %q", heard)
	}
}

// A comment is stored while a tab still waits for its page, or for the comments
// as they were before (#9330).
func TestACommentDuringAJoinReachesWhoJoins(t *testing.T) {
	for _, gap := range []string{"join", "tellThreads"} {
		t.Run(gap, func(t *testing.T) {
			s := startShare(t, newShareFolder(t))
			s.sharePlan()
			first := s.tabJoined(editLink, sam, 81)
			second := s.tab(editLink, kim)
			var tab *guestPeer
			for deadline := time.Now().Add(receiveWait); tab == nil; time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("the tab is not in")
				}
				s.hub.Lock()
				for g := range s.guests {
					if g.who.member == id(editLink) && g.who.person == id(kim) {
						tab = g
					}
				}
				s.hub.Unlock()
			}
			if gap == "tellThreads" {
				second.joinAs(id(82))
				second.next("threads", &object{})
			}
			held := sync.OnceFunc(tab.sending.Unlock)
			tab.sending.Lock()
			defer held()
			if gap == "join" {
				second.put(object{"type": "page-join", "writer": id(82), "fresh": true})
			} else {
				tab.threadsDue()
			}
			for deadline := time.Now().Add(receiveWait); !waitsToSend(gap); time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("nothing waits for the tab")
				}
			}
			first.put(object{"type": "comment", "operation": id(90), "name": "Sam", "comment": page.GuestComment{Block: id(typedBlock), Body: "Why?"}})
			var answer object
			if first.next("commented", &answer); answer["code"] != nil {
				t.Fatal(answer)
			}
			held()
			var got struct{ Threads []page.Thread }
			for len(got.Threads) == 0 {
				second.next("threads", &got)
			}
			if got.Threads[0].Comments[0].Body != "Why?" {
				t.Fatalf("%+v", got)
			}
		})
	}
}

// All programs at one address are one person, and no browser's.
func TestAProgramAndABrowserDoNotUndoEachOther(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	edit := func(op string) object {
		return object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{object{"op": op, "id": id(typedBlock)}}}}
	}
	program := func(op string) error {
		visit := s.pages.Visit(must2(s.addresses().OpenAddress(t.Context(), id(mcpLink)))(t))
		read, err := visit.Read(t.Context())
		must(t, err)
		_, _, err = visit.Edit(t.Context(), read.Revision, edit(op))
		return err
	}
	tab := s.tabJoined(editLink, sam, 81)
	browser := func(op string) {
		t.Helper()
		tab.send(colabschema.PageOp{Edit: edit(op)})
	}

	browser("delete")
	tab.changed()
	var refused *colabschema.BlockRefused
	if err := program("restore"); !errors.As(err, &refused) || refused.Code != "COLAB_GUEST" {
		t.Fatal(err)
	}
	browser("restore")
	tab.changed()

	must(t, program("delete"))
	tab.changed()
	browser("restore")
	var got struct{ Code string }
	if tab.next("page-refused", &got); got.Code != "COLAB_GUEST" {
		t.Fatal(got)
	}
	must(t, program("restore")) // another call, the same address
	tab.changed()
}

func (s *sharer) tabJoined(link, person, writer int) *guestTab {
	s.t.Helper()
	g := s.tab(link, person)
	g.joinAs(id(writer))
	return g
}

func TestAnAddressOpensOnePageUntilItEnds(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	if code, raw := s.post(otherSharedPage, object{"title": "Other", "blocks": blocksOf(t, object{"op": "insert", "id": id(35), "type": "paragraph", "text": "Else."}), "addresses": []sharepage.GivenAddress{givenLink(59, true, "browser", "")}}, nil); code != 204 {
		t.Fatal(code, string(raw))
	}
	for _, path := range []string{"/api/guest/" + id(otherSharedPage), "/api/guest/" + id(7)} {
		if code, raw := s.ask("GET", path, linkSecret(editLink), nil, nil); code != 401 || !strings.Contains(string(raw), shareEnded) {
			t.Fatal(path, code, string(raw))
		}
	}
	wrong := &guestTab{t: t, c: s.dialPage(otherSharedPage), pending: map[string][]json.RawMessage{}}
	wrong.put(object{"type": "open", "secret": linkSecret(editLink), "person": id(sam)})
	wrong.closed()

	editor, viewer := s.tabJoined(editLink, sam, 81), s.tab(viewLink, kim)
	viewer.joinAs("")
	visit := s.pages.Visit(must2(s.addresses().OpenAddress(t.Context(), id(mcpLink)))(t))
	for range 2 {
		s.owner("DELETE", "pages/"+id(sharedPageID)+"/addresses/"+id(editLink), nil, 204)
	}
	editor.closed()
	if code, _ := s.ask("GET", "/api/guest/"+id(sharedPageID), linkSecret(editLink), nil, nil); code != 401 {
		t.Fatal(code)
	}
	late := s.tab(editLink, sam)
	late.closed()
	// The others go on.
	read, err := visit.Read(t.Context())
	must(t, err)
	if _, _, err = visit.Edit(t.Context(), read.Revision, insert(object{"id": id(34), "type": "paragraph", "text": "Still here."}).Edit); err != nil {
		t.Fatal(err)
	}
	viewer.changed()

	s.owner("DELETE", "pages/"+id(sharedPageID), nil, 409)
	s.owner("DELETE", "pages/"+id(sharedPageID)+"/addresses", nil, 204)
	viewer.closed()
	if code, _ := s.tool(mcpAddress(sharedPageID, mcpLink), "read_page", object{}); code != 404 {
		t.Fatal(code)
	}
	if _, err = visit.Read(t.Context()); !errors.Is(err, pageops.ErrEnded) {
		t.Fatal(err)
	}
	if _, _, err = visit.Edit(t.Context(), read.Revision, insert(object{"id": id(36), "type": "paragraph", "text": "Late."}).Edit); !errors.Is(err, pageops.ErrEnded) {
		t.Fatal(err)
	}
	if err = visit.Comment(t.Context(), id(93), pageops.Written{Block: id(34), Text: "Late."}); !errors.Is(err, pageops.ErrEnded) {
		t.Fatal(err)
	}
	// Whoever shared takes the page home and then away.
	home := s.read(200)
	if !strings.Contains(blockText(home.Blocks, 34), "Still here.") {
		t.Fatalf("%+v", home.Blocks)
	}
	s.owner("POST", "pages/"+id(sharedPageID)+"/freeze", nil, 200)
	for range 2 {
		s.owner("DELETE", "pages/"+id(sharedPageID), nil, 204)
	}
	s.read(404)
	if files, err := os.ReadDir(filepath.Join(s.dir, "colab", filesFolder)); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	if code, _ := s.ask("GET", "/api/guest/"+id(otherSharedPage), linkSecret(59), nil, nil); code != 200 {
		t.Fatal(code)
	}
}

func TestPublishingIsAllOrNothingAndCanBeRepeated(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	link := []sharepage.GivenAddress{givenLink(editLink, true, "browser", "")}
	whole := object{"title": "Plan", "blocks": planBlocks(t), "addresses": link}
	with := func(key string, value any) object {
		out := maps.Clone(whole)
		out[key] = value
		return out
	}
	bad := givenLink(editLink, true, "browser", "")
	bad.Hash = "short"
	files := map[string][]byte{id(pictureID): picture}
	// An ID stays with the request that it was noted for, also a refused one.
	last := 600
	fresh := func() int { last++; return last }
	for name, c := range map[string]struct {
		page  object
		files map[string][]byte
	}{
		"no address":          {with("addresses", []sharepage.GivenAddress{}), files},
		"a bad address":       {with("addresses", []sharepage.GivenAddress{bad}), files},
		"no blocks":           {with("blocks", nil), files},
		"bad blocks":          {with("blocks", object{id(3): object{"type": "nothing"}}), files},
		"another field":       {with("html", "<p>"), files},
		"a file is missing":   {whole, nil},
		"a file no one shows": {whole, map[string][]byte{id(38): picture}},
	} {
		if code, raw := s.post(fresh(), c.page, c.files); code != 400 {
			t.Fatal(name, code, string(raw))
		}
	}
	if code, raw := s.post(fresh(), whole, map[string][]byte{id(pictureID): make([]byte, colabmodel.AttachmentPlaintextBytes+1)}); code != 413 {
		t.Fatal(code, string(raw))
	}
	if code, raw := s.post(last, whole, files); code != 409 {
		t.Fatal(code, string(raw))
	}
	var list struct{ Pages []object }
	must(t, json.Unmarshal(s.owner("GET", "pages", nil, 200), &list))
	left, err := os.ReadDir(filepath.Join(s.dir, "colab", filesFolder))
	must(t, err)
	if len(list.Pages) != 0 || len(left) != 0 {
		t.Fatal(list, left)
	}
	for range 2 {
		if code, raw := s.post(sharedPageID, whole, files); code != 204 {
			t.Fatal(code, string(raw))
		}
	}
	must(t, json.Unmarshal(s.owner("GET", "pages", nil, 200), &list))
	if len(list.Pages) != 1 || list.Pages[0]["title"] != "Plan" || len(list.Pages[0]["addresses"].([]any)) != 1 {
		t.Fatal(list)
	}
	s.owner("POST", "pages/"+id(sharedPageID)+"/addresses", givenLink(viewLink, false, "browser", ""), 204)
	s.owner("POST", "pages/"+id(sharedPageID)+"/addresses", givenLink(viewLink, true, "browser", ""), 409)
	s.owner("POST", "pages/"+id(8)+"/addresses", givenLink(58, true, "browser", ""), 404)
}

func TestAnIDOfAnotherPageIsTaken(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	files := map[string][]byte{id(pictureID): picture}
	plan := func(title string, link sharepage.GivenAddress) object {
		return object{"title": title, "blocks": planBlocks(t), "addresses": []sharepage.GivenAddress{link}}
	}
	post := func(want, page int, p object) {
		t.Helper()
		if code, raw := s.post(page, p, files); code != want || want == 409 && string(raw) != `{"code":"SHARE_EXISTS"}` {
			t.Fatal(code, string(raw))
		}
	}
	first, other := givenLink(editLink, true, "browser", ""), givenLink(viewLink, false, "browser", "")
	post(204, sharedPageID, plan("Plan", first))
	tab := s.tabJoined(editLink, sam, 81)
	tab.send(typed("Typed. "))
	tab.changed()
	post(204, sharedPageID, plan("Plan", first)) // the answer was lost
	post(409, sharedPageID, plan("Else", other))
	if text := blockText(s.read(200).Blocks, typedBlock); !strings.Contains(text, "Typed. Start.") {
		t.Fatal(text)
	}

	// The addresses were refused, so there is no page, and no file of it.
	post(409, otherSharedPage, plan("Two", givenLink(editLink, true, "browser", "")))
	s.owner("GET", "pages/"+id(otherSharedPage), nil, 404)
	if left, err := os.ReadDir(filepath.Join(s.dir, "colab", filesFolder)); err != nil || len(left) != 1 {
		t.Fatal(left, err)
	}
	post(204, 9, plan("Two", other)) // another request takes another ID
	if code, _ := s.ask("GET", "/api/guest/"+id(9), linkSecret(viewLink), nil, nil); code != 200 {
		t.Fatal(code)
	}
}

func TestAPageIsSharedAgainAfterItStopped(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	tab := s.tabJoined(editLink, sam, 81)
	tab.send(typed("First time. "))
	tab.changed()
	s.owner("DELETE", "pages/"+id(sharedPageID)+"/addresses", nil, 204)
	home := s.read(200)
	s.owner("POST", "pages/"+id(sharedPageID)+"/freeze", nil, 200)
	s.owner("DELETE", "pages/"+id(sharedPageID), nil, 204)

	files := map[string][]byte{id(pictureID): picture}
	again := object{"title": "Plan", "blocks": home.Blocks, "addresses": []sharepage.GivenAddress{givenLink(59, true, "browser", "")}}
	if code, raw := s.post(sharedPageID, again, files); code != 409 {
		t.Fatal(code, string(raw)) // it needs a new ID
	}
	if code, raw := s.post(otherSharedPage, again, files); code != 204 {
		t.Fatal(code, string(raw))
	}
	if code, _ := s.ask("GET", "/api/guest/"+id(otherSharedPage), linkSecret(editLink), nil, nil); code != 401 {
		t.Fatal("an address of the first time opens the second", code)
	}
	second := &guestTab{t: t, c: s.dialPage(otherSharedPage), pending: map[string][]json.RawMessage{}}
	second.put(object{"type": "open", "secret": linkSecret(59), "person": id(sam)})
	if j := second.joinAs(id(84)); !strings.Contains(blockText(j.Page.Blocks, typedBlock), "First time. Start.") {
		t.Fatalf("%+v", j.Page)
	}
	second.send(typed("Second time. "))
	second.changed()
	if code, raw := s.ask("GET", "/api/guest/"+id(otherSharedPage)+"/files/"+id(pictureID), linkSecret(59), nil, nil); code != 200 || !bytes.Equal(raw, picture) {
		t.Fatal(code)
	}
}

func TestAPageTakesCommentsBeyondWhatItHoldsUncombined(t *testing.T) {
	dir := newShareFolder(t)
	s := startShare(t, dir)
	s.sharePlan()
	agent := s.pages.Visit(must2(s.addresses().OpenAddress(t.Context(), id(mcpLink)))(t))
	browser := must2(s.addresses().OpenAddress(t.Context(), id(editLink)))(t)
	const each = 105 // together they pass the 200 changes of a page
	for n := range each {
		must(t, agent.Comment(t.Context(), id(1000+n), pageops.Written{Block: id(typedBlock), Text: fmt.Sprint("Agent ", n)}))
		// Six people, who have a writer each.
		must(t, s.guestComment(t.Context(), s.visitorOf(browser, id(3000+n%6)), "Visitor", id(2000+n), page.GuestComment{Block: id(typedBlock), Body: fmt.Sprint("Person ", n)}))
	}
	tab := s.tabJoined(editLink, sam, 81)
	tab.send(typed("Typed. "))
	tab.changed()
	check := func(s *runningShare) {
		t.Helper()
		after := s.read(200)
		if len(after.Threads) != 2*each || !strings.Contains(blockText(after.Blocks, typedBlock), "Typed. Start.") {
			t.Fatal(len(after.Threads), blockText(after.Blocks, typedBlock))
		}
	}
	check(s)
	// The first comment is combined by now, and is still its writer's.
	of := func(threads []page.Thread, body string) int {
		return slices.IndexFunc(threads, func(t page.Thread) bool { return t.Comments[0].Body == body })
	}
	threads := s.read(200).Threads
	first := threads[of(threads, "Person 0")].Comments[0]
	must(t, s.guestComment(t.Context(), s.visitorOf(browser, id(3000)), "Again", id(5000), page.GuestComment{Message: first.Id, Revision: first.Revision, Body: "Changed later."}))
	s.stop()
	again := startShare(t, dir)
	check(again)
	if threads = again.read(200).Threads; of(threads, "Changed later.") < 0 || of(threads, "Person 0") >= 0 {
		t.Fatal("the change is gone")
	}
}

func TestOneLargeEditIsKeptAndTheServiceGoesOn(t *testing.T) {
	dir := newShareFolder(t)
	s := startShare(t, dir)
	s.sharePlan()
	agent := s.pages.Visit(must2(s.addresses().OpenAddress(t.Context(), id(mcpLink)))(t))
	var ops []any
	for n := range 6 {
		ops = append(ops, object{"op": "insert", "id": id(6000 + n), "type": "paragraph", "text": strings.Repeat("w", 50_000)})
	}
	p := must2(agent.Read(t.Context()))(t)
	_, _, err := agent.Edit(t.Context(), p.Revision, object{"kind": "blocks", "action": "block.batch", "body": object{"ops": ops}})
	must(t, err)
	must2(agent.Read(t.Context()))(t)
	if n := len(s.read(200).Blocks); n != 8 {
		t.Fatal(n)
	}
	link := []sharepage.GivenAddress{givenLink(400, true, "browser", "")}
	if code, raw := s.post(300, object{"title": "Another", "blocks": blocksOf(t, object{"op": "insert", "id": id(41), "type": "paragraph", "text": "Here."}), "addresses": link}, nil); code != 204 {
		t.Fatal(code, string(raw))
	}
	must(t, agent.Comment(t.Context(), id(1000), pageops.Written{Block: id(6005), Text: "Long."}))
	s.stop()
	if n := len(startShare(t, dir).read(200).Blocks); n != 8 {
		t.Fatal("after a restart", n)
	}
}

// A paste that one frame does not hold (#9118) is stored whole or not at all,
// also on the page that it comes home to.
func TestALargePasteIsWholeOnBothPages(t *testing.T) {
	const blocks = 70 // each brings its ID and place too
	for _, kb := range []int{50, 55, 60, 70, 120, 400, 600} {
		t.Run(fmt.Sprint(kb, " KB"), func(t *testing.T) {
			s := startShare(t, newShareFolder(t))
			s.sharePlan()
			before := len(s.read(200).Blocks)
			kim := s.tabJoined(editLink, kim, 82)
			g := s.tab(editLink, sam)
			at := g.joinAs(id(83))
			parts := partsOf(t, colabschema.PageChange{Number: at.Last + 1, Base: at.Revision, Ops: []colabschema.PageOp{blockEdit(pastedBlocks(kb, blocks))}})
			send := func(g *guestTab, parts []object) {
				for _, part := range parts {
					part["type"] = "page-change"
					g.put(part)
				}
			}
			send(g, parts[:len(parts)-1])
			g.c.CloseNow()
			if n := len(s.read(200).Blocks); n != before {
				t.Fatal("a part of it was stored", n)
			}
			again := s.tab(editLink, sam)
			again.put(object{"type": "page-join", "writer": id(83)})
			var back pageJoined
			again.next("page-joined", &back)
			if !back.Known || back.Last != at.Last || back.Revision != at.Revision {
				t.Fatalf("%+v", back)
			}
			send(again, parts)
			if c := kim.changed(); len(c.Ops) != blocks {
				t.Fatal(len(c.Ops))
			}
			s.owner("DELETE", "pages/"+id(sharedPageID)+"/addresses", nil, 204)
			home := s.read(200).Blocks
			for n := range blocks {
				if got := blockText(home, 6000+n); !strings.Contains(got, strings.Repeat(pastedLine, kb*1000/blocks/len(pastedLine))) {
					t.Fatal(n, len(got))
				}
			}
		})
	}
}

func TestEveryPageThatColabHoldsCanBeShared(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	// JSON writes each of these characters as six bytes.
	text := bytes.Trim(wire(t, strings.Repeat("<&>", 12_000)), `"`)
	one := wire(t, blocksOf(t, object{"op": "insert", "id": id(typedBlock), "type": "paragraph", "text": "TEXT"})[id(typedBlock)])
	blocks := object{}
	for n := range 100 {
		var block object
		must(t, json.Unmarshal(bytes.ReplaceAll(one, []byte(id(typedBlock)), []byte(id(100+n))), &block))
		blocks[id(100+n)] = block
	}
	raw := bytes.ReplaceAll(wire(t, blocks), []byte("TEXT"), text)
	must(t, json.Unmarshal(raw, &blocks))
	link := []sharepage.GivenAddress{givenLink(editLink, true, "browser", "")}
	if code, raw := s.post(sharedPageID, object{"title": "Big", "blocks": blocks, "addresses": link}, nil); code != 204 {
		t.Fatal(code, string(raw))
	}
	if shared := s.read(200); len(shared.Blocks) != 100 || !strings.Contains(blockText(shared.Blocks, 100), string(text)) {
		t.Fatal(len(shared.Blocks))
	}
}

func TestACommentIsTakenWhileOthersChangeThePage(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	a := must2(s.addresses().OpenAddress(t.Context(), id(mcpLink)))(t)
	done := make(chan struct{})
	var editors sync.WaitGroup
	for e := range 3 {
		editors.Go(func() {
			agent := s.pages.Visit(a)
			for n := 0; ; n++ {
				select {
				case <-done:
					return
				default:
				}
				p, err := agent.Read(t.Context())
				if err == nil {
					_, _, err = agent.Edit(t.Context(), p.Revision, insert(object{"id": id(6000 + 100*e + n%100), "type": "paragraph", "text": fmt.Sprint(n)}).Edit)
				}
				if n < 100 && err != nil {
					t.Error("edit", n, err)
				}
				time.Sleep(20 * time.Millisecond) // agents that work, not a flood
			}
		})
	}
	agent := s.pages.Visit(a)
	const comments = 60
	for n := range comments {
		if err := agent.Comment(t.Context(), id(1000+n), pageops.Written{Block: id(typedBlock), Text: fmt.Sprint("Comment ", n)}); err != nil {
			t.Error("comment", n, err)
		}
	}
	close(done)
	editors.Wait()
	if n := len(s.read(200).Threads); n != comments {
		t.Fatal(n)
	}
}

func TestTheDoorIsAClosedList(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	host := strings.TrimPrefix(s.base, "http://")
	guest, app := "/api/guest/"+id(sharedPageID), "/"+id(sharedPageID)
	for _, c := range []struct {
		method, path, secret, origin string
		want                         int
	}{
		{"GET", app, "", "", 200}, {"GET", "/" + id(77), "", "", 200}, {"GET", "/renderer.html", "", "", 200},
		{"GET", "/", "", "", 404}, {"POST", app, "", "", 404}, {"GET", "/sync", "", "", 404}, {"GET", "/reader.html", "", "", 404},
		{"POST", "/.tmt/local/backup", s.ownerKey, "", 404}, {"GET", "/api/guest", linkSecret(editLink), "", 404}, {"GET", "/api/management", s.ownerKey, "", 404},
		{"GET", app + "?x=1", "", "", 400}, {"POST", guest, linkSecret(editLink), "", 404},
		{"GET", guest, linkSecret(editLink), "http://" + host, 200}, {"GET", guest, linkSecret(editLink), "https://evil.example", 400}, {"GET", guest, linkSecret(editLink), "null", 400},
		{"GET", "/owner/pages", "", "", 401}, {"GET", "/owner/pages", linkSecret(editLink), "", 401}, {"GET", "/owner/pages", s.ownerKey, "https://evil.example", 400},
		{"GET", "/owner/pages/" + id(sharedPageID) + "/addresses", s.ownerKey, "", 404}, {"GET", "/owner/", s.ownerKey, "", 404},
		{"GET", mcpAddress(sharedPageID, mcpLink), "", "", 405}, {"POST", mcpAddress(sharedPageID, mcpLink), "", "https://evil.example", 400},
	} {
		more := http.Header{}
		if c.origin != "" {
			more.Set("Origin", c.origin)
		}
		if code, raw := s.ask(c.method, c.path, c.secret, nil, more); code != c.want {
			t.Errorf("%s %s: %d %s, want %d", c.method, c.path, code, raw, c.want)
		}
	}
	r, err := http.NewRequestWithContext(t.Context(), "GET", s.base+guest, nil)
	must(t, err)
	r.Host = "evil.example"
	resp, err := http.DefaultClient.Do(r)
	must(t, err)
	resp.Body.Close()
	if resp.StatusCode != 400 || resp.Header.Get("Referrer-Policy") != "no-referrer" || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal(resp.StatusCode, resp.Header)
	}
}

// tool uses a tool as an MCP client does that has the address.
func (s *sharer) tool(path, name string, arguments object) (int, object) {
	s.t.Helper()
	call := wire(s.t, object{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": object{"name": name, "arguments": arguments}})
	code, raw := s.ask("POST", path, "", bytes.NewReader(call), http.Header{"Content-Type": {"application/json"}, "Accept": {"application/json, text/event-stream"}})
	var out struct {
		Result struct {
			IsError           bool
			StructuredContent object
		}
	}
	if code == 200 {
		must(s.t, json.Unmarshal(raw, &out))
		if out.Result.IsError || out.Result.StructuredContent == nil {
			s.t.Fatal(string(raw))
		}
	}
	return code, out.Result.StructuredContent
}

func mcpAddress(page, link int) string { return "/mcp/" + id(page) + "/" + linkSecret(link) }

func TestMCPNeedsItsOwnKindOfAddress(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	if code, page := s.tool(mcpAddress(sharedPageID, mcpLink), "read_page", object{}); code != 200 || page["title"] != "Plan" || page["right"] != "edit" {
		t.Fatal(code, page)
	}
	for _, wrong := range []string{mcpAddress(sharedPageID, editLink), mcpAddress(sharedPageID, 9), mcpAddress(otherSharedPage, mcpLink), "/mcp/" + id(sharedPageID) + "/"} {
		if code, _ := s.tool(wrong, "read_page", object{}); code != 404 {
			t.Fatal(wrong, code)
		}
	}
}

func TestOneAddressLeavesRoomForTheOthers(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	for n := range shareSocketsOfOne {
		s.tabJoined(editLink, sam, 100+n)
	}
	extra := s.tab(editLink, sam)
	var err error
	for err == nil {
		_, _, err = extra.read()
	}
	if websocket.CloseStatus(err) != websocket.StatusTryAgainLater {
		t.Fatal(err)
	}
	s.tab(viewLink, kim).joinAs("")
}

func TestAShareServiceTakesOnlyItsOwnFolder(t *testing.T) {
	exe, err := os.Executable()
	must(t, err)
	app, err := testApp()
	must(t, err)
	s := startShare(t, newShareFolder(t))
	if _, err := OpenShare(t.Context(), s.dir, exe, 0, app); err == nil || !strings.Contains(err.Error(), "running already") {
		t.Fatal(err)
	}
	s.stop()
	if serve, err := Bind(t.Context(), s.dir, exe, app); !errors.Is(err, errIsShared) {
		t.Fatal(serve, err)
	}
	open := newShareFolder(t)
	must(t, os.Mkdir(open, 0o755))
	if _, err := OpenShare(t.Context(), open, exe, 0, app); err == nil || !strings.Contains(err.Error(), "nobody else") {
		t.Fatal(err)
	}
	fixed := newShareFolder(t)
	must(t, os.Mkdir(fixed, 0o500))
	if _, err := OpenShare(t.Context(), fixed, exe, 0, app); err == nil {
		t.Fatal("a folder that cannot be written was taken")
	}
	must(t, os.Chmod(fixed, 0o700))
	normal := start(t)
	if _, err := OpenShare(t.Context(), normal.root, exe, 0, app); !errors.Is(err, errNotShared) {
		t.Fatal("a normal Colab was taken", err)
	}
	// An earlier build kept its pages in space.db.
	must(t, os.WriteFile(filepath.Join(s.dir, "colab", "space.db"), []byte("pages"), 0o600))
	before, whole := tree(t, s.dir), must2(filepath.EvalSymlinks(s.dir))(t)
	_, err = OpenShare(t.Context(), s.dir, exe, 0, app)
	if err == nil || !strings.Contains(err.Error(), "tmt page share-service '"+whole+"'") || !strings.Contains(err.Error(), "tmt page share stop PAGE") {
		t.Fatal(err)
	}
	if after := tree(t, s.dir); !maps.Equal(before, after) {
		t.Fatal("the refusal changed the folder", before, after)
	}
}

func TestAShareServiceKeepsWhatIsLeftOfALostPageStore(t *testing.T) {
	exe, err := os.Executable()
	must(t, err)
	app, err := testApp()
	must(t, err)
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	s.stop()
	folder := filepath.Join(must2(filepath.EvalSymlinks(s.dir))(t), "colab")
	database := filepath.Join(folder, pagestore.DatabaseName)
	whole, err := os.ReadFile(database)
	must(t, err)
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err = os.Remove(database + suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	refused := func(left string, more ...string) {
		t.Helper()
		before := tree(t, s.dir)
		h, err := OpenShare(t.Context(), s.dir, exe, 0, app)
		if err == nil {
			must(t, h.Close())
			t.Fatal("it started without its pages")
		}
		for _, part := range append(more, "nothing in", "colab/pages.db", "colab/"+left+" is still there", "tmt page share-service BACKUP", "-new'") {
			if !strings.Contains(err.Error(), part) {
				t.Fatalf("%q is not in: %v", part, err)
			}
		}
		if !maps.Equal(before, tree(t, s.dir)) {
			t.Fatal("the refusal changed the folder")
		}
	}
	refused(filesFolder)
	must(t, os.WriteFile(database+"-wal", []byte("left by a kill"), 0o600))
	refused(filesFolder, "belongs to no other", "move pages.db-wal and pages.db-shm away")
	must(t, os.Remove(database+"-wal"))
	kept, away := filepath.Join(folder, filesFolder), filepath.Join(t.TempDir(), filesFolder)
	must(t, os.Rename(kept, away))
	refused(shareKeyName)
	must(t, os.Rename(away, kept))

	files := tree(t, kept)
	if len(files) != 1 {
		t.Fatal(files)
	}
	must(t, os.WriteFile(database, nil, 0o600)) // a store without any page
	startShare(t, s.dir).stop()
	if !maps.Equal(files, tree(t, kept)) {
		t.Fatal("a start with an empty store removed files")
	}

	must(t, os.WriteFile(database, whole, 0o600)) // put back, everything is there
	again := startShare(t, s.dir)
	again.read(200)
	if code, raw := again.ask("GET", "/api/guest/"+id(sharedPageID)+"/files/"+id(pictureID), linkSecret(editLink), nil, nil); code != 200 || !bytes.Equal(raw, picture) {
		t.Fatal(code)
	}
	again.owner("DELETE", "pages/"+id(sharedPageID)+"/addresses", nil, 204)
	again.owner("POST", "pages/"+id(sharedPageID)+"/freeze", nil, 200)
	again.owner("DELETE", "pages/"+id(sharedPageID), nil, 204)
	again.stop()
	must(t, os.WriteFile(filepath.Join(kept, id(77)), []byte("left by a kill"), 0o600))
	startShare(t, s.dir).stop()
	if left := tree(t, kept); len(left) != 0 {
		t.Fatal("files stayed after the service removed its last page", left)
	}
}

// tree is every file below a folder with its content.
func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	must(t, filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		out[path] = string(raw)
		return err
	}))
	return out
}

// killedShare starts the service as a process of its own.
func (s *sharer) killedShare() (kill func()) {
	kill, _ = s.startKilled("__share")
	return kill
}

// startKilled also gives what the service prints after its address.
func (s *sharer) startKilled(how string) (kill func(), said *bufio.Reader) {
	t := s.t
	t.Helper()
	exe, err := os.Executable()
	must(t, err)
	cmd := exec.CommandContext(t.Context(), exe, how, s.dir)
	cmd.Env = releasedEnvironment(t, filepath.Dir(s.dir))
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, clitest.Start(cmd))
	kill = sync.OnceFunc(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	t.Cleanup(kill)
	said = bufio.NewReader(out)
	line, err := said.ReadString('\n')
	if err != nil {
		t.Fatal("the service did not start", err)
	}
	s.at(strings.TrimSpace(line))
	return kill, said
}

func TestWhatWasConfirmedLastsThroughAKillAndACopy(t *testing.T) {
	s := &sharer{t: t, dir: newShareFolder(t)}
	kill := s.killedShare()
	s.sharePlan()
	key := s.ownerKey
	s.owner("DELETE", "pages/"+id(sharedPageID)+"/addresses/"+id(viewLink), nil, 204)
	first, second := s.tabJoined(editLink, sam, 81), s.tabJoined(editLink, kim, 82)
	first.send(typed("Before the kill. "))
	first.changed()
	second.changed()
	first.put(object{"type": "comment", "operation": id(90), "name": "Sam", "comment": page.GuestComment{Block: id(typedBlock), Body: "Kept?"}})
	var answer object
	if first.next("commented", &answer); answer["code"] != nil {
		t.Fatal(answer)
	}
	if _, said := s.tool(mcpAddress(sharedPageID, mcpLink), "edit_blocks", object{"ops": []any{object{"op": "insert", "id": id(37), "type": "paragraph", "text": "By an agent."}}}); said["revision"] == nil {
		t.Fatal(said)
	}
	first.changed()
	kill()
	copied := newShareFolder(t)
	must(t, os.CopyFS(copied, os.DirFS(s.dir)))
	must(t, filepath.WalkDir(copied, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Chmod(path, 0o700)
		}
		return os.Chmod(path, 0o600)
	}))
	stray := strings.Repeat("a", 64)
	must(t, os.WriteFile(filepath.Join(s.dir, "colab", filesFolder, stray), []byte("left by a kill"), 0o600))

	for _, dir := range []string{s.dir, copied} {
		again := &sharer{t: t, dir: dir}
		kill := again.killedShare()
		if again.ownerKey != key {
			t.Fatal("the key of whoever shares changed")
		}
		after := again.read(200)
		if text := blockText(after.Blocks, typedBlock); !strings.Contains(text, "Before the kill. Start.") || !strings.Contains(blockText(after.Blocks, 37), "By an agent.") || len(after.Threads) != 1 || after.Threads[0].Comments[0].Body != "Kept?" {
			t.Fatalf("%s %+v", text, after.Threads)
		}
		if code, raw := again.ask("GET", "/api/guest/"+id(sharedPageID)+"/files/"+id(pictureID), linkSecret(editLink), nil, nil); code != 200 || !bytes.Equal(raw, picture) {
			t.Fatal(code)
		}
		if code, _ := again.ask("GET", "/api/guest/"+id(sharedPageID), linkSecret(viewLink), nil, nil); code != 401 {
			t.Fatal("an ended address opened again", code)
		}
		// The tab sends its change again, because the answer could be lost.
		tab := again.tab(editLink, sam)
		if j := tab.joinAs(id(81)); !j.Known || j.Last != 1 {
			t.Fatalf("%+v", j)
		}
		tab.send(typed("After. "))
		tab.changed()
		if text := blockText(again.read(200).Blocks, typedBlock); !strings.Contains(text, "After. Before the kill. Start.") {
			t.Fatal(text)
		}
		names, err := os.ReadDir(filepath.Join(dir, "colab", filesFolder))
		must(t, err)
		if len(names) != 1 || slices.ContainsFunc(names, func(e os.DirEntry) bool { return e.Name() == stray }) {
			t.Fatal(names)
		}
		kill()
	}
}

func TestAKillBetweenAPagesFilesAndItsTextLeavesNoPage(t *testing.T) {
	s := &sharer{t: t, dir: newShareFolder(t)}
	must(t, os.WriteFile(s.dir+diesWithAFile, nil, 0o600))
	kill := s.killedShare()
	page := object{"title": "Plan", "blocks": planBlocks(t), "addresses": []sharepage.GivenAddress{givenLink(editLink, true, "browser", "")}}
	files := map[string][]byte{id(pictureID): picture}
	body, header := s.publishForm(page, files)
	if code, raw := s.stage(sharedPageID); code != 200 {
		t.Fatal(code, string(raw))
	}
	r, err := http.NewRequestWithContext(t.Context(), "POST", s.base+"/owner/pages/"+id(sharedPageID), body)
	must(t, err)
	r.Header = header.Clone()
	r.Header.Set("Authorization", "Bearer "+s.ownerKey)
	if resp, err := http.DefaultClient.Do(r); err == nil {
		resp.Body.Close()
		t.Fatal("the service answered", resp.StatusCode)
	}
	kill()
	stored := func() int {
		t.Helper()
		names, err := os.ReadDir(filepath.Join(s.dir, "colab", filesFolder))
		must(t, err)
		return len(names)
	}
	if stored() != 1 {
		t.Fatal("the kill came before the file:", stored())
	}
	must(t, os.Remove(s.dir+diesWithAFile))
	kill = s.killedShare()
	s.read(404)
	if code, _ := s.ask("GET", "/api/guest/"+id(sharedPageID), linkSecret(editLink), nil, nil); code != 401 {
		t.Fatal("an address without a page opened", code)
	}
	if stored() != 1 { // the store never had a page, so the file could be of a lost one
		t.Fatal("files beside an empty store:", stored())
	}
	if code, raw := s.post(sharedPageID, page, files); code != 204 {
		t.Fatal(code, string(raw))
	}
	kill()
	kill = s.killedShare()
	if stored() != 1 {
		t.Fatal("files of no page stayed:", stored())
	}
	if code, raw := s.ask("GET", "/api/guest/"+id(sharedPageID)+"/files/"+id(pictureID), linkSecret(editLink), nil, nil); code != 200 || !bytes.Equal(raw, picture) {
		t.Fatal(code)
	}
}

func TestABackupOfARunningShareServiceStarts(t *testing.T) {
	s := &sharer{t: t, dir: newShareFolder(t)}
	s.killedShare()
	s.sharePlan()
	tab := s.tabJoined(editLink, sam, 81)
	tab.send(typed("Saved. "))
	tab.changed()
	to := newShareFolder(t)
	report, err := BackupShare(t.Context(), s.dir, to)
	must(t, err)
	if report.Pages != 1 || report.Attachments != 1 {
		t.Fatalf("%+v", report)
	}
	tab.send(typed("Later. ")) // the service goes on
	tab.changed()
	s.owner("DELETE", "pages/"+id(sharedPageID)+"/addresses/"+id(viewLink), nil, 204)

	again := startShare(t, to)
	if text := blockText(again.read(200).Blocks, typedBlock); !strings.Contains(text, "Saved. Start.") || strings.Contains(text, "Later") {
		t.Fatal(text)
	}
	if n, err := again.OpenAddresses(t.Context()); err != nil || n != 3 {
		t.Fatal(n, err) // as they were then
	}
	if code, raw := again.ask("GET", "/api/guest/"+id(sharedPageID)+"/files/"+id(pictureID), linkSecret(viewLink), nil, nil); code != 200 || !bytes.Equal(raw, picture) {
		t.Fatal(code)
	}
	if _, err = BackupShare(t.Context(), s.dir, to); !errors.Is(err, ErrBackup) {
		t.Fatal(err)
	}
	if _, err = BackupShare(t.Context(), start(t).root, newShareFolder(t)); !errors.Is(err, ErrBackup) {
		t.Fatal("a normal Colab was copied as a service")
	}
}

// fullDisk is a store for files on a disk without room.
type fullDisk struct{ sharepage.Files }

func (fullDisk) Put(string, []byte) error { return &os.PathError{Op: "write", Err: sys.ErrDiskFull} }

// noRoomToJoin lets the page store of root answer a new writer as a full disk
// does, until the returned function is called: a table that counts by itself
// has no number left.
func noRoomToJoin(t *testing.T, root string) (room func()) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(root, "colab", pagestore.DatabaseName)+"?mode=rw&_pragma=busy_timeout(5000)")
	must(t, err)
	t.Cleanup(func() { db.Close() })
	run := func(query string) {
		t.Helper()
		_, err := db.ExecContext(t.Context(), query)
		must(t, err)
	}
	run(`CREATE TABLE full(n INTEGER PRIMARY KEY AUTOINCREMENT);
		INSERT INTO full VALUES(9223372036854775807);
		CREATE TRIGGER full BEFORE INSERT ON writers BEGIN INSERT INTO full VALUES(NULL); END`)
	return func() {
		t.Helper()
		run("DROP TRIGGER full; DROP TABLE full")
	}
}

func TestWhoFindsNoRoomToWriteIsTold(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	s.sharePlan()
	room := noRoomToJoin(t, s.dir)
	g := s.tab(editLink, sam)
	g.put(object{"type": "page-join", "writer": id(81), "fresh": true})
	var refused object
	if g.next("page-refused", &refused); len(refused) != 1 || refused["code"] != shareDisk {
		t.Fatal(refused)
	}
	g.closed()
	if j := s.tab(viewLink, kim).joinAs(""); j.Page == nil {
		t.Fatal("who only reads needs no room")
	}
	room()
	g = s.tabJoined(editLink, sam, 81)
	g.send(typed("Once. "))
	g.changed()
	if text := blockText(s.read(200).Blocks, typedBlock); strings.Count(text, "Once.") != 1 {
		t.Fatal(text)
	}
}

func TestAPageWhoseFilesFindNoRoomIsNotPublished(t *testing.T) {
	s := startShare(t, newShareFolder(t))
	whole := object{"title": "Plan", "blocks": planBlocks(t), "addresses": []sharepage.GivenAddress{givenLink(editLink, true, "browser", "")}}
	files := map[string][]byte{id(pictureID): picture}
	folder := s.pages.Files
	s.pages.Files = fullDisk{folder}
	if code, raw := s.post(sharedPageID, whole, files); code != 507 || string(raw) != `{"code":"SHARE_DISK"}` {
		t.Fatal(code, string(raw))
	}
	s.read(404)
	s.pages.Files = folder
	if code, raw := s.post(sharedPageID, whole, files); code != 204 {
		t.Fatal(code, string(raw))
	}
}
