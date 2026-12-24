package serve

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/test/colabpages"
)

// lockReleased is told of every lock released, on the goroutine that released it.
var lockReleased atomic.Pointer[func(r lockRank, who string)]

// lockTaken is told of every lock about to be taken, with those its goroutine holds.
var lockTaken atomic.Pointer[func(r lockRank, held []lockRank)]

// watchLockOrder makes every test of this package fail on a lock taken out of
// order, also where no other goroutine happened to turn it into a deadlock.
func watchLockOrder() {
	var mu sync.Mutex
	held := map[string][]lockRank{}
	lockOrder.take = func(r lockRank) {
		who := goroutine()
		mu.Lock()
		defer mu.Unlock()
		if n := len(held[who]); n > 0 && held[who][n-1] >= r {
			panic(fmt.Sprintf("lock %d taken while holding %v", r, held[who]))
		}
		if then := lockTaken.Load(); then != nil {
			(*then)(r, held[who])
		}
		held[who] = append(held[who], r)
	}
	lockOrder.release = func(r lockRank) {
		who := goroutine()
		if then := lockReleased.Load(); then != nil {
			defer (*then)(r, who)
		}
		mu.Lock()
		defer mu.Unlock()
		for i, one := range held[who] {
			if one == r {
				held[who] = append(held[who][:i:i], held[who][i+1:]...)
				break
			}
		}
		if len(held[who]) == 0 {
			delete(held, who)
		}
	}
}

// goroutine names the caller by the first line of its stack: "goroutine N [".
func goroutine() string {
	stack := make([]byte, 64)
	name, _, _ := bytes.Cut(stack[:runtime.Stack(stack, false)], []byte(" ["))
	return string(name)
}

func TestLocksAreTakenInOneOrder(t *testing.T) {
	s := Server{edits: pageLocks{rank: pageRank}, sharing: pageLocks{rank: sharingRank}}
	inOrder := func(take ...func() func()) (ok bool) {
		defer func() { ok = recover() == nil }()
		for _, one := range take {
			defer one()()
		}
		return
	}
	sharing := func() func() { return s.sharing.lock(id(1)) }
	page := func() func() { return s.edits.lock(id(1)) }
	write := func() func() { s.writer.Lock(); return s.writer.Unlock }
	broadcast := func() func() { s.hub.Lock(); return s.hub.Unlock }
	if !inOrder(sharing, page, write, broadcast) || !inOrder(page, broadcast) || !inOrder(write, broadcast) {
		t.Error("the order the serve uses is refused")
	}
	if inOrder(page, sharing) || inOrder(write, page) || inOrder(broadcast, write) || inOrder(broadcast, page) || inOrder(page, page) {
		t.Error("a lock taken out of order is not noticed")
	}
	if len(s.edits.pages) != 0 {
		t.Errorf("%d locks kept for pages without an edit", len(s.edits.pages))
	}
}

// heldInput is the decoder child's input. A child whose input has the words in
// the program's .hold file says so in .held, and waits until .hold is gone. A
// killed test never removes it, so the wait ends with the decoder's deadline.
func heldInput() io.Reader {
	hold := os.Args[0] + ".hold"
	words, err := os.ReadFile(hold)
	if err != nil {
		return os.Stdin
	}
	raw, err := io.ReadAll(os.Stdin)
	if err != nil || !bytes.Contains(raw, words) {
		return bytes.NewReader(raw)
	}
	if os.WriteFile(os.Args[0]+".held", nil, 0o600) == nil {
		for end := time.Now().Add(heldDeadline); err == nil && time.Now().Before(end); {
			time.Sleep(time.Millisecond)
			_, err = os.Stat(hold)
		}
	}
	return bytes.NewReader(raw)
}

// heldDeadline is what a decode may take there; its owner then ends the child.
const heldDeadline = colabdecoder.RaceScale * 10 * time.Second

// heldServe has two pages and a decoder whose child can be held.
type heldServe struct {
	*fixture
	program string
	a, b    *websocket.Conn
}

const firstText, slowText = "<p>one</p>\n<p>two</p>\n<p>three</p>", "<p>slow edit</p>"

func startHeld(t *testing.T) *heldServe {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "cs-")
	must(t, err)
	t.Cleanup(func() { must(t, colabpages.RemoveAll(root)) })
	exe, err := os.Executable()
	must(t, err)
	program := filepath.Join(t.TempDir(), "colab")
	must(t, os.Symlink(exe, program))
	h := &heldServe{fixture: serveAt(t, root, program, ""), program: program}
	must(t, h.owner.Decoder.SetDeadline(heldDeadline))
	for n := 1; n <= 2; n++ {
		must(t, h.owner.Create(t.Context(), id(n), h.local, object{"meta": object{"title": "P", "layout": "column"}, "html": "<p>zero</p>"}))
	}
	h.register(t, 4)
	h.register(t, 5)
	// Another device wrote some of the content, so a child makes the edits.
	for n := 1; n <= 2; n++ {
		h.edit(t, page.Writer{ID: id(4), Seed: [32]byte{4}}, id(n), 50+n, firstText)
	}
	h.a, h.b = h.dial(t, 4), h.dial(t, 5)
	return h
}

// slow sends a save of page 1 and returns once its child holds it. The result
// releases the child.
func (h *heldServe) slow(t *testing.T, n int, fields object) (release func()) {
	t.Helper()
	must(t, os.WriteFile(h.program+".hold", []byte("slow edit"), 0o600))
	h.save(t, h.a, id(1), n, strings.Replace(firstText, "<p>one</p>", slowText, 1), fields)
	settle(func() error { _, err := os.Stat(h.program + ".held"); return err }, func(err error) bool { return err == nil })
	_, err := os.Stat(h.program + ".held")
	must(t, err)
	return sync.OnceFunc(func() { must(t, os.Remove(h.program+".hold")) })
}

func (h *heldServe) save(t *testing.T, c *websocket.Conn, page string, n int, to string, fields object) {
	t.Helper()
	all := object{"operationId": id(n), "source": encode([]byte(to)), "baseSha256": digest([]byte(firstText)), "sourceSha256": digest([]byte(to))}
	for k, v := range fields {
		all[k] = v
	}
	h.sendPage(t, c, page, "save", all)
}

func (h *heldServe) html(t *testing.T, page string) string {
	t.Helper()
	text, _ := h.read(t, page).Content["html"].(string)
	return text
}

func hunk(line int, from, to string) object {
	return object{"hunks": []object{{"oldStart": line, "old": from, "new": to}}}
}

func TestASaveDoesNotWaitForAnotherPage(t *testing.T) {
	h := startHeld(t)
	release := h.slow(t, 10, nil)
	defer release()
	h.save(t, h.b, id(2), 11, "<p>quick</p>", nil)
	if out := receive(t, h.b, "saveresult"); out["state"] != "committed" {
		t.Fatal(out)
	}
	if text := h.html(t, id(1)); text != firstText {
		t.Fatalf("the held edit is already there: %s", text)
	}
	release()
	if out := receive(t, h.a, "saveresult"); out["state"] != "committed" {
		t.Fatal(out)
	}
	if one, two := h.html(t, id(1)), h.html(t, id(2)); !strings.Contains(one, slowText) || two != "<p>quick</p>" {
		t.Fatalf("page 1: %s\npage 2: %s", one, two)
	}
}

func TestEditsOfOnePageWaitForEachOther(t *testing.T) {
	h := startHeld(t)
	release := h.slow(t, 10, hunk(1, "<p>one</p>\n", slowText+"\n"))
	defer release()
	h.save(t, h.b, id(1), 11, strings.Replace(firstText, "three", "THREE", 1), hunk(3, "<p>three</p>", "<p>THREE</p>"))
	waiting := func() int {
		h.edits.mu.Lock()
		defer h.edits.mu.Unlock()
		if one := h.edits.pages[id(1)]; one != nil {
			return one.users
		}
		return 0
	}
	if n := settle(waiting, func(n int) bool { return n == 2 }); n != 2 {
		t.Fatalf("%d edits of the page at once", n)
	}
	release()
	for _, c := range []*websocket.Conn{h.a, h.b} {
		if out := receive(t, c, "saveresult"); out["state"] != "committed" {
			t.Fatal(out)
		}
	}
	if text := h.html(t, id(1)); text != slowText+"\n<p>two</p>\n<p>THREE</p>" {
		t.Fatalf("an edit was lost: %s", text)
	}
	if n := settle(waiting, func(n int) bool { return n == 0 }); n != 0 {
		t.Fatalf("the lock is kept for %d edits", n)
	}
}

// Whatever moves the page while an edit is prepared, the edit is prepared again
// on the new state or refused. It is never applied to the old one.
func TestAnEditOfAPageThatMovedIsPreparedAgain(t *testing.T) {
	for _, c := range []struct {
		name   string
		fields object
		move   func(*testing.T, *heldServe)
		state  string
		code   any
		text   string
	}{
		{"merged into another edit", hunk(1, "<p>one</p>\n", slowText+"\n"), moveText, "committed", nil, slowText + "\n<p>two</p>\n<p>moved</p>"},
		{"no merge asked", nil, moveText, "rejected", "COLAB_STALE_BASE", "<p>one</p>\n<p>two</p>\n<p>moved</p>"},
		{"another page was made", nil, func(t *testing.T, h *heldServe) { h.otherPage(t, 70) }, "committed", nil, strings.Replace(firstText, "<p>one</p>", slowText, 1)},
		{"archived", nil, func(t *testing.T, h *heldServe) { h.manage(t, "page.archive", object{"pageId": id(1)}) }, "rejected", nil, firstText},
		{"new epoch", nil, func(t *testing.T, h *heldServe) { h.revoke(t, 5) }, "", nil, firstText},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel() // each has its own serve; one after another they take a race build 33 s
			h := startHeld(t)
			release := h.slow(t, 10, c.fields)
			defer release()
			c.move(t, h)
			release()
			if c.state == "" {
				// The edit names the old epoch: its socket ends without a receipt.
				if _, raw, err := h.a.Read(t.Context()); err == nil && bytes.Contains(raw, []byte("committed")) {
					t.Fatalf("%s", raw)
				}
			} else if out := receive(t, h.a, "saveresult"); out["state"] != c.state || c.code != nil && out["code"] != c.code {
				t.Fatal(out)
			}
			if text := h.html(t, id(1)); text != c.text {
				t.Fatalf("the page shows %s", text)
			}
		})
	}
}

func moveText(t *testing.T, h *heldServe) {
	t.Helper()
	h.edit(t, h.local, id(1), 60, strings.Replace(firstText, "three", "moved", 1))
}

func (h *heldServe) edit(t *testing.T, w page.Writer, to string, op int, source string) {
	t.Helper()
	h.writer.Lock()
	defer h.writer.Unlock()
	view, err := h.owner.Read(t.Context(), to)
	must(t, err)
	pub, err := h.owner.PrepareContent(t.Context(), view, w, id(op), colabdecoder.ContentEdit{Source: source})
	must(t, err)
	_, _, err = h.owner.Commit(t.Context(), pub)
	must(t, err)
}
