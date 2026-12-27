package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/colabpages"
)

// serveUntilKilled is the serve a test kills: a process of its own.
func serveUntilKilled(root string) int {
	exe, err := os.Executable()
	if err == nil {
		var app *App
		if app, err = testApp(); err == nil {
			var s *Server
			if s, err = Bind(context.Background(), root, exe, app); err == nil {
				err = s.Run(context.Background(), "attached")
			}
		}
	}
	fmt.Fprintln(os.Stderr, "serve ended:", err)
	return 1
}

// killedServe starts a serve on root and returns how to reach and how to kill it.
func killedServe(t *testing.T, root string) (*http.Client, func()) {
	t.Helper()
	exe, err := os.Executable()
	must(t, err)
	cmd := exec.CommandContext(t.Context(), exe, "__serve", root)
	cmd.Env = append(releasedEnvironment(t, root), colabpages.Env()...)
	cmd.Stderr = os.Stderr
	must(t, clitest.Start(cmd))
	kill := sync.OnceFunc(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	t.Cleanup(kill)
	dial := func(ctx context.Context) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", filepath.Join(root, "colab", "door.sock"))
	}
	if err := settle(func() error {
		c, err := dial(t.Context())
		if err == nil {
			err = c.Close()
		}
		return err
	}, func(err error) bool { return err == nil }); err != nil {
		t.Fatal("the serve did not start", err)
	}
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx) }}
	t.Cleanup(tr.CloseIdleConnections)
	return &http.Client{Transport: tr}, kill
}

// typist is one device that edits a shared block and adds blocks of its own.
// It sends an edit again, as it was, until the serve says it is stored.
type typist struct {
	n      int
	r      *rand.Rand
	text   string // what its editor shows
	made   int
	waits  object // the edit without an answer yet
	stored []string
	answer chan struct{} // one for every stored edit
}

const sharedText = "The block everyone types in."

func (w *typist) next() {
	if w.waits != nil {
		return
	}
	w.made++
	// One character of its own, so no merge can split it or take it for another.
	mark := string(rune(0x4e00 + w.n*1000 + w.made))
	op := object{"op": "insert", "id": id(w.n*100000 + w.made), "type": "paragraph", "text": mark}
	if w.r.Intn(4) > 0 {
		text := []rune(w.text)
		at := w.r.Intn(len(text) + 1)
		next := string(text[:at]) + mark + string(text[at:])
		op = object{"op": "text", "id": id(70), "base": w.text, "set": next, "overlap": "both"}
		w.text = next
	}
	w.waits = object{"operationId": id(w.n*10000000 + w.made), "ops": []any{op}, "mark": mark}
}

// edit sends edits until the serve is gone.
func (w *typist) edit(ctx context.Context, client *http.Client, space string, header http.Header) error {
	c, _, err := websocket.Dial(ctx, "ws://localhost/sync", &websocket.DialOptions{HTTPClient: client, HTTPHeader: header, Subprotocols: []string{protocol}})
	if err != nil {
		return nil
	}
	defer c.CloseNow()
	for {
		w.next()
		raw, err := json.Marshal(object{"version": 1, "space": space, "page": id(1), "epoch": "1", "type": "blocks", "operationId": w.waits["operationId"], "ops": w.waits["ops"]})
		if err != nil {
			return err
		}
		if c.Write(ctx, websocket.MessageText, raw) != nil {
			return nil
		}
		_, raw, err = c.Read(ctx)
		if err != nil {
			return nil
		}
		var out object
		if err := json.Unmarshal(raw, &out); err != nil {
			return err
		}
		if out["type"] != "blocksresult" || out["state"] != "committed" {
			return errors.New(string(raw))
		}
		w.stored = append(w.stored, w.waits["mark"].(string))
		w.waits = nil
		select {
		case w.answer <- struct{}{}:
		case <-ctx.Done():
			return nil
		}
	}
}

// Whenever the serve dies, every edit it acknowledged is on the page once, and
// one it did not acknowledge is there once after the device sends it again.
func TestAKilledServeLosesAndRepeatsNoEdit(t *testing.T) {
	f := start(t)
	must(t, f.owner.CreateIn(t.Context(), id(1), f.local, object{"html": "", "meta": object{"title": "Board", "pageType": "blocks"}, "blocks": object{}}, ""))
	f.register(t, 4)
	f.register(t, 5)
	tab := f.dial(t, 4)
	f.send(t, tab, "blocks", object{"operationId": id(60), "ops": []any{object{"op": "insert", "id": id(70), "type": "paragraph", "text": sharedText}}})
	if out := receive(t, tab, "blocksresult"); out["state"] != "committed" {
		t.Fatal(out)
	}
	space := f.Space()
	tab.CloseNow()
	f.halt(t)

	r := rand.New(rand.NewSource(8101))
	devices := []*typist{}
	answer := make(chan struct{})
	for n := 4; n <= 5; n++ {
		devices = append(devices, &typist{n: n, r: rand.New(rand.NewSource(int64(n))), text: sharedText, answer: answer})
	}
	resent := 0
	for round := range 4 {
		client, kill := killedServe(t, f.root)
		for _, w := range devices {
			if w.waits != nil {
				resent++
			}
		}
		ctx, stop := context.WithCancel(t.Context())
		ended := make(chan error, len(devices))
		for _, w := range devices {
			go func() { ended <- w.edit(ctx, client, space, device(t, w.n)) }()
		}
		for range 10 + r.Intn(15) {
			select {
			case <-answer:
			case err := <-ended:
				t.Fatalf("round %d: an edit got no answer: %v", round, err)
			case <-time.After(receiveWait):
				t.Fatal("no edit was stored")
			}
		}
		if round < 3 {
			kill() // with both devices in the middle of their next edit
		}
		stop()
		for range devices {
			if err := <-ended; err != nil {
				t.Fatalf("round %d: %v", round, err)
			}
		}
		kill()
	}

	exe, err := os.Executable()
	must(t, err)
	after := serveAt(t, f.root, exe, "")
	blocks := after.read(t, id(1)).Content["blocks"].(object)
	var page strings.Builder
	for _, block := range blocks {
		page.WriteString(block.(object)["text"].(object)["s"].(string))
	}
	total := 0
	for _, w := range devices {
		total += len(w.stored)
		for _, mark := range w.stored {
			if n := strings.Count(page.String(), mark); n != 1 {
				t.Errorf("edit %s is on the page %d times", mark, n)
			}
		}
	}
	if total < 30 || resent == 0 {
		t.Fatalf("%d edits and %d sent again prove nothing", total, resent)
	}
	t.Logf("%d edits, %d sent again after a kill", total, resent)
}
