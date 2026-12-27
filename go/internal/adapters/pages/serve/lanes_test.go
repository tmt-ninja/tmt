package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// only returns the server's one peer.
func (f *fixture) only(t *testing.T) *peer {
	t.Helper()
	f.hub.Lock()
	defer f.hub.Unlock()
	if len(f.peers) != 1 {
		t.Fatalf("%d peers, want one", len(f.peers))
	}
	for p := range f.peers {
		return p
	}
	return nil
}

func (f *fixture) ack(t *testing.T, c *websocket.Conn) {
	t.Helper()
	f.send(t, c, "ack", object{"cursors": []any{}})
}

// config asks for the object configuration. Without Remote's origin the
// answer is a typed refusal, which is enough to see when it is answered.
func (f *fixture) config(t *testing.T, c *websocket.Conn, n int) {
	t.Helper()
	f.send(t, c, "object", object{"requestId": id(n), "request": object{"method": "config"}})
}

func answered(t *testing.T, c *websocket.Conn, n int, code string) {
	t.Helper()
	got := receive(t, c, "object-result")
	if got["requestId"] != id(n) || got["result"].(object)["error"].(object)["code"] != code {
		t.Fatalf("request %d: %v; want %s", n, got, code)
	}
}

func (f *fixture) saveText(t *testing.T, c *websocket.Conn, n int, from, to string) {
	t.Helper()
	f.send(t, c, "save", object{"operationId": id(n), "source": encode([]byte(to)), "baseSha256": digest([]byte(from)), "sourceSha256": digest([]byte(to))})
}

func lanePage(t *testing.T) (*fixture, *websocket.Conn) {
	t.Helper()
	f := start(t)
	f.create(t)
	f.register(t, 4)
	c := f.dial(t, 4)
	f.hello(t, c, 4)
	// The subscribe that ends hello has no reply of its own.
	f.send(t, c, "savestatus", object{"operationId": id(99)})
	receive(t, c, "saveresult")
	f.ack(t, c)
	return f, c
}

func TestFullHubKeepsTabsInSyncAndReopeningCatchesUp(t *testing.T) {
	f, reader := lanePage(t)
	f.register(t, 5)
	writer := f.dial(t, 5)
	f.hello(t, writer, 5)
	var spare *websocket.Conn
	for range 14 {
		spare = f.dial(t, 5)
		f.hello(t, spare, 5)
	}

	// A refused upgrade must be a capacity response, not a dropped connection.
	dial := func(ctx context.Context) *websocket.Conn {
		t.Helper()
		c, resp, err := websocket.Dial(ctx, "ws://localhost/sync", &websocket.DialOptions{
			HTTPClient: f.client, HTTPHeader: device(t, 5), Subprotocols: []string{protocol},
		})
		if err == nil {
			t.Cleanup(func() { c.CloseNow() })
			return c
		}
		if resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
			t.Fatalf("expected HTTP 503, got %v", err)
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if dial(ctx) != nil {
		t.Fatal("accepted a seventeenth tab")
	}

	f.saveText(t, writer, 60, "first", "second")
	if got := receive(t, writer, "saveresult"); got["operationId"] != id(60) || got["state"] != "committed" {
		t.Fatal(got)
	}
	live := receive(t, reader, "broadcast")
	if live["envelope"] == nil || live["envelopeHash"] == nil {
		t.Fatal("broadcast missing the saved update")
	}

	// CloseNow can return before the server has removed the peer. Retry
	// only a capacity refusal, with one deadline for the whole reconnect.
	must(t, spare.CloseNow())
	retry, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	for retry.Err() == nil {
		if reopened := dial(retry); reopened != nil {
			requireCaughtUp(t, f.hello(t, reopened, 5), live)
			return
		}
	}
	t.Fatal("closing a tab did not release its slot")
}

func requireCaughtUp(t *testing.T, tail []object, live object) {
	t.Helper()
	for _, entry := range tail {
		if entry["envelopeHash"] == live["envelopeHash"] && entry["envelope"] == live["envelope"] {
			return
		}
	}
	t.Fatalf("reopened tab missed broadcast %v", live["envelopeHash"])
}

func TestLiveQueueOverflowDisconnectsOnlyTheSlowTab(t *testing.T) {
	f, slow := lanePage(t)
	p := f.only(t)
	f.register(t, 5)
	writer := f.dial(t, 5)
	f.hello(t, writer, 5)

	// Consume the live window without returning credit. Feed small replies
	// through the normal sender so the frame count, not the byte cap, binds.
	for n := range frameWindow {
		f.config(t, slow, 200+n)
		answered(t, slow, 200+n, "no-object-channel")
	}
	sc := scope{f.Space(), id(1), "1"}
	queueReply := func(n int) {
		t.Helper()
		must(t, p.send(sc, "object-result", object{"requestId": id(n), "result": object{"ok": object{}}}))
	}
	save := func(n int, from, to string) object {
		t.Helper()
		f.saveText(t, writer, n, from, to)
		if got := receive(t, writer, "saveresult"); got["operationId"] != id(n) || got["state"] != "committed" {
			t.Fatal(got)
		}
		live := receive(t, writer, "broadcast")
		if live["envelope"] == nil || live["envelopeHash"] == nil {
			t.Fatal("broadcast missing the saved update")
		}
		return live
	}

	// The first broadcast fills the last slot. The tab must still be able
	// to return a credit at the limit and receive the oldest queued reply.
	const limit = 1024
	for n := range limit - 1 {
		queueReply(300 + n)
	}
	queued := save(60, "first", "second")
	f.ack(t, slow)
	if got := receive(t, slow, "object-result"); got["requestId"] != id(300) {
		t.Fatal("out of order after returning one credit", got)
	}

	// Replace that one reply. The next broadcast must close only this tab.
	queueReply(300 + limit)
	overflow := save(61, "second", "third")
	ctx, cancel := context.WithTimeout(t.Context(), receiveWait)
	defer cancel()
	if _, _, err := slow.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("expected disconnect on overflow, got %v", err)
	}
	after := save(62, "third", "fourth")
	tail := f.hello(t, f.dial(t, 4), 4)
	for _, live := range []object{queued, overflow, after} {
		requireCaughtUp(t, tail, live)
	}
}

func TestDocumentRequestsDoNotWaitForAnObjectRequest(t *testing.T) {
	f, c := lanePage(t)
	held := &turn{make(chan struct{}), make(chan struct{})}
	f.only(t).lanes.objects <- laneFrame{turn: held}
	<-held.reached
	for n := range objectQueue + 1 {
		f.config(t, c, 200+n)
	}
	answered(t, c, 200+objectQueue, "unavailable") // Past the peer's bound.
	f.saveText(t, c, 60, "first", "second")
	if got := receive(t, c, "saveresult"); got["state"] != "committed" {
		t.Fatal(got)
	}
	receive(t, c, "broadcast")
	close(held.done)
	for n := range objectQueue {
		f.ack(t, c)
		answered(t, c, 200+n, "no-object-channel")
	}
}

// The browser takes a capacity error only with its limit; without one it
// closed the connection, and every upload on it.
func TestAPeerWithTooManyUnfinishedUploadsNamesTheLimit(t *testing.T) {
	var got object
	reply := func(result object) error { got = result; return nil }
	fail := func(code string) error { return reply(object{"error": refusedObject(code)}) }
	must(t, replyOutcome(reply, fail, nil, objectchannel.ErrFull))
	if want := (object{"error": object{"code": "capacity", "limit": "active-intents"}}); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}

// A held writer is a slow save. Object requests and the acks their replies
// need must pass it, while the save's own status must not.
func TestOnlyDocumentRequestsWaitForASave(t *testing.T) {
	f, c := lanePage(t)
	f.writer.Lock()
	f.saveText(t, c, 60, "first", "second")
	f.send(t, c, "savestatus", object{"operationId": id(60)})
	for n := range 2 * frameWindow {
		f.config(t, c, 200+n)
		answered(t, c, 200+n, "no-object-channel")
		f.ack(t, c)
	}
	f.writer.Unlock()
	for range 2 {
		got := receive(t, c, "saveresult")
		if got["state"] != "committed" {
			t.Fatal("status overtook its save", got)
		}
		if got["sourceSha256"] == nil {
			break
		}
	}
}

// The writer is held for as long as a page is saved. An attachment read
// answers without it, and only to a device the page still admits.
func TestAttachmentsResolveBesideASave(t *testing.T) {
	f, _ := lanePage(t)
	f.writer.Lock()
	_, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	p, stranger := &peer{server: f.Server}, &peer{server: f.Server}
	must(t, json.Unmarshal([]byte(device(t, 4).Get("Tmt-Device-Context")), &p.device))
	must(t, json.Unmarshal([]byte(device(t, 9).Get("Tmt-Device-Context")), &stranger.device))
	missing := colabmodel.AttachmentSelector{Kind: "document-current", AttachmentID: id(80), DescriptorHash: strings.Repeat("0", 64)}
	resolve := func(p *peer) error {
		done := make(chan error, 1)
		go func() {
			_, _, err := p.objectReference(scope{f.Space(), id(1), "1"})(t.Context(), missing)
			done <- err
		}()
		select {
		case err := <-done:
			return err
		case <-time.After(requestWait):
			t.Error("an attachment read waited for the writer")
			return nil
		}
	}
	admitted := resolve(p)
	refused := resolve(stranger)
	folded := p.objects.fold != nil && stranger.objects.fold == nil
	f.writer.Unlock()
	if admitted == nil || !errors.Is(refused, objectchannel.ErrDenied) || !folded {
		t.Fatal("wrong admission beside a save", admitted, refused, folded)
	}
}

func TestHelloKeepsItsPlaceAmongObjectRequests(t *testing.T) {
	f, c := lanePage(t)
	f.writer.Lock()
	f.saveText(t, c, 60, "first", "second") // Holds the hello back.
	f.config(t, c, 200)
	answered(t, c, 200, "no-object-channel")
	f.ack(t, c)
	f.send(t, c, "hello", object{"device": id(4), "membershipRevision": "0", "cursors": []any{}})
	f.config(t, c, 201)
	f.writer.Unlock()
	receive(t, c, "saveresult")
	f.ack(t, c)
	receive(t, c, "broadcast")
	f.ack(t, c)
	for receive(t, c, "catchup")["more"] != false {
		f.ack(t, c)
	}
	f.ack(t, c)
	answered(t, c, 201, "no-object-channel")
}

// Object replies come from their own lane, but an object's chunks stay
// consecutive on the wire.
func TestObjectRepliesNeverSplitAChunkedBroadcast(t *testing.T) {
	f, c := lanePage(t)
	c.SetReadLimit(frameLimit)
	var source strings.Builder
	for i := range 24576 {
		source.WriteString(digest([]byte(fmt.Sprint(i))))
	}
	go func() {
		_, err := Edit(t.Context(), f.root, f.Server.exe, id(1), id(60), func(*page.View) (colabdecoder.ContentEdit, error) {
			return colabdecoder.ContentEdit{Source: source.String()}, nil
		})
		if err != nil {
			t.Error(err)
		}
		// Answered behind every broadcast of this publication.
		f.send(t, c, "savestatus", object{"operationId": id(99)})
	}()
	// A mint replies long after its last look at the hub. Send such a reply
	// each time the queue ends in the middle of an object.
	p := f.only(t)
	sc := scope{f.Space(), id(1), "1"}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for sent := 0; sent < 64; {
			select {
			case <-stop:
				return
			default:
			}
			p.output.Lock()
			var last struct {
				Type         string
				Index, Count int
			}
			if n := len(p.output.pending); n > 0 {
				_ = json.Unmarshal(p.output.pending[n-1], &last)
			}
			p.output.Unlock()
			if last.Type == "chunk" && last.Index+1 < last.Count {
				_ = p.send(sc, "object-result", object{"requestId": id(200), "result": object{"ok": object{}}})
				sent++
			}
		}
	}()
	defer func() { close(stop); <-stopped }()
	left, chunks := 0, 0
	for done := false; !done; {
		ctx, cancel := context.WithTimeout(t.Context(), receiveWait)
		_, raw, err := c.Read(ctx)
		cancel()
		must(t, err)
		var got object
		must(t, json.Unmarshal(raw, &got))
		if left != 0 && got["type"] != "chunk" {
			t.Fatalf("%s arrived with %d chunks left", got["type"], left)
		}
		switch got["type"] {
		case "broadcast":
			if _, chunked := got["envelope"].(object); chunked {
				left = -1 // The first chunk carries the count.
			}
		case "saveresult":
			done = true
		case "chunk":
			if left < 0 {
				left = int(got["count"].(float64))
			}
			left--
			chunks++
		}
		f.ack(t, c)
	}
	if chunks < 2 {
		t.Fatal("nothing was chunked")
	}
}

func TestAPanicInOneFrameEndsOnlyItsSocket(t *testing.T) {
	f, healthy := lanePage(t)
	// A peer without its server panics in whatever it handles.
	broken := &peer{conn: f.dial(t, 4)}
	broken.startLanes()
	broken.dispatch(frame{Type: "hello"})
	broken.dispatch(frame{Type: "object"})
	broken.lanes.finish()
	if !broken.lanes.closed.Load() {
		t.Fatal("the broken socket stayed open")
	}
	if err := broken.run(frame{Type: "hello"}); !errors.Is(err, net.ErrClosed) {
		t.Fatal("a closed socket ran a frame", err)
	}
	f.saveText(t, healthy, 300, "first", "second")
	if got := receive(t, healthy, "saveresult"); got["operationId"] != id(300) {
		t.Fatal(got)
	}
}
