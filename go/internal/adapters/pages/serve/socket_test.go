package serve

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pagedecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/objectchannel"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	objects "github.com/tmt-ninja/tmt/go/internal/extobjects"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/colabpages"
)

func TestMain(m *testing.M) {
	if len(os.Args) == 5 && os.Args[1] == "__move" {
		os.Exit(moveUntilKilled(os.Args[2], os.Args[3], os.Args[4]))
	}
	if len(os.Args) > 1 && os.Args[1] == "__decoder" {
		os.Exit(runDecoder())
	}
	if len(os.Args) == 3 && os.Args[1] == "__serve" {
		os.Exit(colabpages.Run(func() int { return serveUntilKilled(os.Args[2]) }))
	}
	if len(os.Args) == 3 && os.Args[1] == "__share" {
		os.Exit(shareUntilKilled(os.Args[2], func(l net.Listener) net.Listener { return l }))
	}
	if len(os.Args) == 3 && os.Args[1] == "__share-end-unanswered" {
		os.Exit(shareUntilKilled(os.Args[2], func(l net.Listener) net.Listener { return &unanswered{Listener: l} }))
	}
	watchLockOrder()
	os.Exit(colabpages.Twice(m, func(m interface{ Run() int }) int { return clitest.RunGuarded(m, false) }))
}

func id(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012x", n) }
func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
func wire(t testing.TB, v any) []byte { t.Helper(); b, err := json.Marshal(v); must(t, err); return b }

type fixture struct {
	*Server
	root   string
	client *http.Client
	done   chan error
}

func start(t *testing.T) *fixture { return startWithCore(t, "") }

func startWithCore(t testing.TB, core string) *fixture {
	t.Helper()
	root, err := os.MkdirTemp("", "cs-")
	must(t, err)
	t.Cleanup(func() { must(t, colabpages.RemoveAll(root)) })
	exe, err := os.Executable()
	must(t, err)
	if pagedecoder.RaceScale > 1 {
		// The decoder runs this race-instrumented test binary. Go's default
		// one-second exit sleep alone exceeds a list fold's 500 ms and
		// consumes ReadStorage's entire one-second socket budget (#8428).
		// invoke clears the child environment, so set only this option at
		// exec. Keep the detector, exit status and parent budgets intact.
		program := filepath.Join(t.TempDir(), "decoder")
		must(t, os.Symlink(exe, program+".test"))
		must(t, clitest.LinkScript(program, "#!/bin/sh\nGORACE=atexit_sleep_ms=0 exec \"$0.test\" \"$@\"\n"))
		exe = program
	}
	return serveAt(t, root, exe, core)
}

func testApp() (*App, error) {
	return ReadApp(fstest.MapFS{
		"index.html":    {Data: []byte(`<head></head><script src="./assets/owner.js"></script>`)},
		"renderer.html": {Data: []byte("opaque")}, "mockup-renderer.html": {Data: []byte("opaque-mockup")}, "reader.html": {Data: []byte("<head></head>")},
		"assets/owner.js": {Data: []byte("owner")}, "assets/recovery.js": {Data: []byte("reconnect")}, "assets/app.css": {Data: []byte("body{}")},
	})
}

func serveAt(t testing.TB, root, exe, core string) *fixture {
	t.Helper()
	app, err := testApp()
	must(t, err)
	s, err := Bind(t.Context(), root, exe, app)
	must(t, err)
	s.core = core
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", s.Path)
	}}
	f := &fixture{s, root, &http.Client{Transport: tr}, make(chan error, 1)}
	go func() { f.done <- s.Run(context.Background(), "attached"); close(f.done) }()
	t.Cleanup(func() {
		s.Stop()
		select {
		case err := <-f.done:
			must(t, err)
		case <-time.After(5 * time.Second):
			t.Errorf("serve did not exit within 5 s; it was here:\n%s", serveStacks())
			// The test has failed. How long the stop goes on tells a slow one
			// from one that never ends.
			late := time.Now()
			select {
			case err := <-f.done:
				t.Logf("it ended %v later: %v", time.Since(late), err)
			case <-time.After(30 * time.Second):
				t.Logf("30 s later it still runs, here:\n%s", serveStacks())
			}
		}
		tr.CloseIdleConnections()
	})
	return f
}

// serveStacks says what every goroutine of a serve does at this moment.
func serveStacks() string {
	all := make([]byte, 4<<20)
	all = all[:runtime.Stack(all, true)]
	var of []string
	for one := range strings.SplitSeq(string(all), "\n\n") {
		if strings.Contains(one, "serve.(*Server)") {
			of = append(of, one)
		}
	}
	return strings.Join(of, "\n\n")
}

// settle re-reads until a projection the server bounds by its own budget is
// present: the list's display fold and Remote attachment usage never wait, so
// one read may omit them. It returns the last read for the caller to assert.
func settle[T any](read func() T, ready func(T) bool) T {
	deadline := time.Now().Add(30 * time.Second)
	for {
		v := read()
		if ready(v) || time.Now().After(deadline) {
			return v
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// folded reports whether the list fold has published page at revision, the
// state work activity and list rows read their owner and display from.
func (f *fixture) folded(page, revision string) bool {
	f.activity.mu.Lock()
	defer f.activity.mu.Unlock()
	row, ok := f.activity.pages[page]
	return ok && row.revision == revision
}

// Waits bound by decoder children, so race builds scale them as they scale the
// decoder's own deadline.
const (
	requestWait     = pagedecoder.RaceScale * 6 * time.Second
	receiveWait     = pagedecoder.RaceScale * 8 * time.Second
	publicationWait = pagedecoder.RaceScale * 5 * time.Second
)

func (f *fixture) request(t testing.TB, method, path string, body []byte, h http.Header, want int) []byte {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), requestWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, bytes.NewReader(body))
	must(t, err)
	if h != nil {
		req.Header = h.Clone()
	}
	resp, err := f.client.Do(req)
	must(t, err)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	must(t, err)
	if resp.StatusCode != want {
		t.Fatalf("%s status %d: %s", path, resp.StatusCode, data)
	}
	return data
}

func device(t testing.TB, n int) http.Header {
	remote := pagemodel.SigningPublicKey([32]byte{9})
	c := spacestore.DeviceContext{ID: id(n), Revision: 1, Owner: true, Name: "Laptop", Origin: "http://localhost", PublicKey: encode(remote[:]), Kind: "browser"}
	return http.Header{"Tmt-Device-Context": {string(wire(t, c))}}
}
func proof(purpose string, key [32]byte, issued uint64) pagemodel.DeviceProof {
	var input []byte
	for _, b := range [][]byte{[]byte("tmt-ext-cert-v1"), []byte("colab"), []byte(purpose), key[:], []byte(number(issued))} {
		input = binary.BigEndian.AppendUint32(input, uint32(len(b)))
		input = append(input, b...)
	}
	seed := [32]byte{9}
	sig := ed25519.Sign(ed25519.NewKeyFromSeed(seed[:]), input)
	return pagemodel.DeviceProof{PublicKey: encode(key[:]), IssuedAt: issued, Signature: encode(sig)}
}

func (f *fixture) register(t testing.TB, n int) {
	now := uint64(time.Now().UnixMilli())
	req := spacestore.Registration{ID: id(n), Sign: proof("sign", pagemodel.SigningPublicKey([32]byte{byte(n)}), now), Enc: proof("enc", [32]byte{7}, now)}
	h := device(t, n)
	const path = "/api/devices/register"
	first := f.request(t, "POST", path, wire(t, req), h, 200)
	retry := f.request(t, "POST", path, wire(t, req), h, 200)
	if !bytes.Equal(first, retry) || !bytes.Contains(first, []byte("issuerStatement")) {
		t.Fatal("unstable registration")
	}
	req.Sign = req.Enc
	f.request(t, "POST", path, wire(t, req), h, 403)
}
func (f *fixture) create(t *testing.T) {
	body := wire(t, Management{Space: f.Space(), Page: id(1), Revision: "1", ID: id(33), Operation: "page.create", Payload: encode(wire(t, Create{Page: id(1), Title: "Welcome", Source: "first"}))})
	code, _, err := Post(t.Context(), f.root, ManagementPath, body)
	must(t, err)
	if code != 200 {
		t.Fatalf("create %d", code)
	}
}

func TestPublicEntriesUseRemoteMountForMountedAndRootForwardedRequests(t *testing.T) {
	f := start(t)
	for _, mount := range []string{"/r/abcdefghijklmnop/x/colab/", "/r/234567abcdefghij/x/colab/"} {
		for _, entry := range []string{mount + "p/00000000", "/p/00000000"} {
			for _, owner := range []bool{true, false} {
				h := http.Header{}
				if owner {
					h = device(t, 4)
				}
				h.Set("Tmt-Mount", mount)
				got := string(f.request(t, "GET", "/"+strings.TrimPrefix(strings.TrimPrefix(entry, mount), "/"), nil, h, 200))
				if !strings.Contains(got, `content="`+mount+`"`) || !strings.Contains(got, `src="`+mount+`assets/recovery.js"`) || strings.Contains(got, f.Space()) || strings.Contains(got, id(1)) {
					t.Fatal(got)
				}
			}
		}
	}
	for _, mount := range []string{"", "../", "//evil.test/r/abcdefghijklmnop/x/colab/", "/r/abcdefghijklmnop/x/remote/", "/r/ABCDEFGHIJKLMNOP/x/colab/", "/r/abcdefghijklmn01/x/colab/", "/r/abcdefghijklmnop/x/colab/?next=/"} {
		f.request(t, "GET", "/p/00000000", nil, http.Header{"Tmt-Mount": {mount}}, 400)
	}
	f.request(t, "GET", "/p/00000000", nil, http.Header{"Tmt-Mount": {"/r/abcdefghijklmnop/x/colab/", "/r/abcdefghijklmnop/x/colab/"}}, 400)
	f.request(t, "GET", "/assets/owner.js", nil, nil, 403)
	f.request(t, "GET", "/assets/owner.js", nil, device(t, 4), 200)
}
func TestStorageRoutesRefuseForwardedLocalAndUnpairedBrowserRequests(t *testing.T) {
	f := start(t)
	f.create(t)
	body := wire(t, object{"version": 1, "page": id(1), "dryRun": true})
	for _, name := range []string{local + "storage", local + "reclaim"} {
		f.request(t, "POST", name, body, device(t, 4), 403)
		f.request(t, "POST", name, body, http.Header{"Tmt-Mount": {"/r/abcdefghijklmnop/x/colab/"}}, 403)
	}
	for _, name := range []string{"/api/storage", "/api/storage/reclaim"} {
		f.request(t, "POST", name, body, http.Header{"Tmt-Device-Context": {"malformed"}}, 403)
		f.request(t, "POST", name, body, device(t, 4), 403)
	}
	f.register(t, 4)
	for _, name := range []string{"/api/storage", local + "storage"} {
		var h http.Header
		if name == "/api/storage" {
			h = device(t, 4)
		}
		var result spacestore.Usage
		must(t, json.Unmarshal(f.request(t, "POST", name, body, h, 200), &result))
		if result.Content <= 0 || result.Page != id(1) {
			t.Fatal(result)
		}
	}
}

func (f *fixture) dial(t testing.TB, n int, offers ...string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws://localhost/sync", &websocket.DialOptions{HTTPClient: f.client, HTTPHeader: device(t, n), Subprotocols: append([]string{protocol}, offers...)})
	must(t, err)
	t.Cleanup(func() { conn.CloseNow() })
	return conn
}
func (f *fixture) send(t testing.TB, c *websocket.Conn, kind string, fields object) {
	t.Helper()
	f.sendPage(t, c, id(1), kind, fields)
}
func (f *fixture) sendPage(t testing.TB, c *websocket.Conn, page, kind string, fields object) {
	t.Helper()
	fields["version"], fields["space"], fields["page"], fields["epoch"], fields["type"] = 1, f.Space(), page, "1", kind
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	must(t, c.Write(ctx, websocket.MessageText, wire(t, fields)))
}
func receive(t testing.TB, c *websocket.Conn, kind string) object {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), receiveWait)
	defer cancel()
	_, raw, err := c.Read(ctx)
	must(t, err)
	var fields object
	must(t, json.Unmarshal(raw, &fields))
	if fields["type"] != kind {
		t.Fatalf("wanted %s, got %.320s", kind, raw)
	}
	return fields
}
func (f *fixture) hello(t *testing.T, c *websocket.Conn, n int) []object {
	f.send(t, c, "hello", object{"device": id(n), "membershipRevision": "0", "cursors": []any{}})
	var entries []object
	for range 15 {
		out := receive(t, c, "catchup")
		for _, stream := range out["streams"].([]any) {
			for _, e := range stream.(object)["tail"].([]any) {
				entries = append(entries, e.(object))
			}
		}
		f.send(t, c, "ack", object{"cursors": []any{}})
		if out["more"] == false {
			f.send(t, c, "subscribe", object{"cursors": []any{}})
			return entries
		}
	}
	t.Fatal("unbounded catchup")
	return nil
}
func TestTwoOwnerTabsAppendBroadcastRetryAndCatchUpOverMountedSocketTwice(t *testing.T) {
	for i := range 2 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			f := start(t)
			f.create(t)
			f.register(t, 4)
			f.register(t, 5)
			a, b := f.dial(t, 4), f.dial(t, 5)
			if len(f.hello(t, a, 4)) != 1 || len(f.hello(t, b, 5)) != 1 {
				t.Fatal("missing seed")
			}
			snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, id(1))
			must(t, err)
			var first object
			for n, c := range map[int]*websocket.Conn{4: a, 5: b} {
				if snap.Authority.Head.Revision != 2 {
					t.Fatal("missing signed initial page share")
				}
				obj, err := pagemodel.SealObject(pagemodel.ObjectContext{Space: f.Space(), Page: id(1), Epoch: "1", Kind: "update", Namespace: "content", AuthorDevice: id(n), MembershipRevision: "2", StreamSeq: "1"}, snap.Secret, [32]byte{byte(n)}, []byte("opaque update"))
				must(t, err)
				hash, err := obj.Hash()
				must(t, err)
				fields := object{"streamId": id(n), "seq": "1", "envelopeHash": encode(hash[:]), "envelope": encode(obj.Bytes())}
				if n == 4 {
					first = fields
				}
				f.send(t, c, "append", fields)
				if receive(t, c, "receipt")["envelopeHash"] != fields["envelopeHash"] {
					t.Fatal("wrong receipt")
				}
				for _, tab := range []*websocket.Conn{a, b} {
					msg := receive(t, tab, "broadcast")
					if msg["envelope"] != fields["envelope"] || msg["streamId"] != id(n) {
						t.Fatal("wrong broadcast")
					}
				}
				raw, err := f.owner.Store.Payload(t.Context(), spacestore.Stream{Page: id(1), ID: id(n), Epoch: 1}, 1)
				must(t, err)
				if !bytes.Equal(raw, obj.Bytes()) {
					t.Fatal("stored bytes changed")
				}
			}
			f.send(t, a, "append", first)
			receive(t, a, "receipt")
			b.CloseNow()
			reopened := f.dial(t, 5)
			tail := f.hello(t, reopened, 5)
			if len(tail) != 3 {
				t.Fatalf("tail %d", len(tail))
			}
			found := false
			for _, entry := range tail {
				if entry["envelopeHash"] == first["envelopeHash"] && entry["envelope"] == first["envelope"] {
					found = true
				}
			}
			if !found {
				t.Fatal("reopened tab lost the first update")
			}
			// This response is also an ordering barrier: an extra broadcast
			// after the retry would be read instead of the resumed catchup.
			f.send(t, a, "subscribe", object{"cursors": []any{object{"namespace": "content", "streamId": id(4), "seq": "1", "envelopeHash": first["envelopeHash"]}}})
			frame := receive(t, a, "catchup")
			if frame["membershipHead"] == nil {
				t.Fatal("missing membership proof on resume")
			}
		})
	}
}
func TestAServiceReplacementFinishesAnAdmittedSaveBeforeClosingTheSocket(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	origin := f.dial(t, 4)
	f.writer.Lock()
	locked := true
	defer func() {
		if locked {
			f.writer.Unlock()
		}
	}()
	observer := f.dial(t, 4)
	source := []byte("<p>Saved before replacement</p>")
	f.send(t, origin, "save", object{"operationId": id(25), "baseSha256": digest([]byte("first")), "sourceSha256": digest(source), "source": encode(source)})
	deadline := time.Now().Add(5 * time.Second)
	for {
		f.send(t, observer, "savestatus", object{"operationId": id(25)})
		if receive(t, observer, "saveresult")["state"] == "pending" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("save never admitted")
		}
	}
	go f.Stop()
	for {
		f.gate.Lock()
		draining := f.draining
		f.gate.Unlock()
		if draining {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("replacement did not start draining")
		}
		runtime.Gosched()
	}
	f.send(t, observer, "savestatus", object{"operationId": id(25)})
	if receive(t, observer, "saveresult")["state"] != "pending" {
		t.Fatal("missing pending state")
	}
	if _, err := os.Stat(f.Path); err != nil {
		t.Fatal(err)
	}
	f.writer.Unlock()
	locked = false
	select {
	case err := <-f.done:
		must(t, err)
	case <-time.After(15 * time.Second):
		t.Fatal("replacement failed to drain")
	}
	if _, err := os.Stat(f.Path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("socket survived")
	}
	exe, err := os.Executable()
	must(t, err)
	next, err := Bind(t.Context(), f.root, exe, nil)
	must(t, err)
	defer next.Discard()
	v, err := next.owner.Read(t.Context(), id(1))
	must(t, err)
	if v.Content["html"] != string(source) {
		t.Fatal("admitted save lost")
	}
	out, err := next.owner.Store.Recorded(t.Context(), next.Space(), id(1), "1", next.local.ID, id(25))
	must(t, err)
	if out == nil || out.Status != "committed" {
		t.Fatal("missing durable receipt")
	}
}

// One process owns a space: a second serve is refused before it opens the store,
// and the first goes on.
func TestASecondServeIsRefusedWhileOneOwnsTheSpace(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	exe, err := os.Executable()
	must(t, err)
	// The key is read between the lock and the store, so without it a serve that
	// passed the lock fails in another way.
	key := filepath.Join(f.root, "colab", "owner.key")
	must(t, os.Rename(key, key+".away"))
	if _, err = Bind(t.Context(), f.root, exe, nil); !errors.Is(err, spacestore.ErrAlreadyServing) {
		t.Fatal("a second serve", err)
	}
	must(t, os.Rename(key+".away", key))
	c := f.dial(t, 4, "colab-commit-position-v1")
	source := []byte("still here")
	f.send(t, c, "save", object{"operationId": id(25), "baseSha256": digest([]byte("first")), "sourceSha256": digest(source), "source": encode(source)})
	if got := receive(t, c, "saveresult"); got["state"] != "committed" {
		t.Fatal(got)
	}
}

func TestRemoteEventsRotateOnceAndTombstoneUnknownDevices(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 2)
	const path = "/.tmt/remote/device-events"
	h := http.Header{"Tmt-Device-Event": {"1"}}
	event := func(n, revision int) []byte {
		return wire(t, object{"type": "device.revoked", "deviceId": id(n), "grantRevision": revision})
	}
	f.request(t, "POST", path, event(2, 2), nil, 400)
	f.request(t, "POST", path, event(2, 1), h, 200)
	f.request(t, "POST", path, event(3, 2), h, 200)
	f.request(t, "POST", path, wire(t, object{"type": "device.renamed", "deviceId": id(2), "grantRevision": 2, "name": "Office"}), h, 200)
	now := uint64(time.Now().UnixMilli())
	req := spacestore.Registration{ID: id(3), Sign: proof("sign", pagemodel.SigningPublicKey([32]byte{3}), now), Enc: proof("enc", [32]byte{7}, now)}
	f.request(t, "POST", "/api/devices/register", wire(t, req), device(t, 3), 403)
	f.register(t, 2)
	catalog, err := f.Catalog(t.Context())
	must(t, err)
	if catalog.Pages[0].Epoch != "1" {
		t.Fatal("stale or unknown event rotated epoch")
	}
	// Remote includes its mount on every callback, including device events.
	mounted := h.Clone()
	mounted.Set("Tmt-Mount", "/r/abcdefghijklmnop/x/colab/")
	for _, bad := range []http.Header{
		{"Tmt-Device-Event": {"1"}, "Tmt-Mount": {"/r/abcdefghijklmnop/x/other/"}},
		{"Tmt-Device-Event": {"1"}, "Tmt-Mount": {mounted.Get("Tmt-Mount")}, "Tmt-Device-Context": {"{}"}},
	} {
		f.request(t, "POST", path, event(2, 2), bad, 403)
	}
	f.request(t, "POST", path, event(2, 2), mounted, 200)
	ended, err := f.Catalog(t.Context())
	must(t, err)
	if ended.Pages[0].Epoch != "1" {
		t.Fatal("the page changed its key before a write")
	}
	if changed, err := f.owner.FreshKey(t.Context(), id(1)); err != nil || !changed {
		t.Fatal(changed, err)
	}
	rotated, err := f.Catalog(t.Context())
	must(t, err)
	if rotated.Pages[0].Epoch != "2" {
		t.Fatal("mounted callback did not rotate the page")
	}
	f.request(t, "POST", path, event(2, 2), h, 200)
	if changed, err := f.owner.FreshKey(t.Context(), id(1)); err != nil || changed {
		t.Fatal(changed, err)
	}
	f.signed(t) // In the background, and it moves the revision of every page.
	updated, err := f.Catalog(t.Context())
	must(t, err)
	if updated.Pages[0].Epoch != "2" || updated.Token == catalog.Token {
		t.Fatal("rotation or list invalidation")
	}
	view, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	if view.Revision != updated.Pages[0].Revision || view.Content["html"] != "first" {
		t.Fatal("lost baseline or stale listed revision")
	}
	// The re-seal reads epoch 1's retained secret; the current one is not "earlier".
	if secret, err := f.owner.Store.EarlierSecret(t.Context(), f.owner.Key, id(1), 1); err != nil || secret == [32]byte{} {
		t.Fatal("epoch 1 secret not retained", err)
	}
	if _, err := f.owner.Store.EarlierSecret(t.Context(), f.owner.Key, id(1), 2); err == nil {
		t.Fatal("the current epoch read as earlier")
	}
	f.request(t, "POST", "/api/storage", []byte("{}"), device(t, 2), 403)
}

func TestListedTitleRequiresCurrentVerifiedProgress(t *testing.T) {
	f := start(t)
	f.create(t)
	f.request(t, "GET", "/api/pages", nil, nil, 403)
	var tokens []string
	read := func() spacestore.Catalog {
		t.Helper()
		tokens = tokens[:0]
		c := settle(func() spacestore.Catalog {
			raw := f.request(t, "GET", "/api/pages", nil, device(t, 4), 200)
			if bytes.Contains(raw, []byte(`"expiresAtMs":`)) || bytes.Contains(raw, []byte(`"warnings":`)) {
				t.Fatal("retired cloud fields in page discovery")
			}
			var c spacestore.Catalog
			must(t, json.Unmarshal(raw, &c))
			tokens = append(tokens, c.Token)
			return c
		}, func(c spacestore.Catalog) bool { return len(c.Pages) == 1 && c.Pages[0].Title != "" })
		if len(c.Pages) != 1 || c.Pages[0].Title != "Welcome" {
			t.Fatal("missing display title")
		}
		for _, token := range tokens {
			if token != c.Token {
				t.Fatal("display fold changed list progress")
			}
		}
		return c
	}
	first := read()
	cached, err := f.Catalog(t.Context())
	must(t, err)
	if cached.Pages[0].Title != "Welcome" || cached.Token != first.Token {
		t.Fatal("display projection changed list progress")
	}
	f.register(t, 2)
	f.request(t, "POST", "/.tmt/remote/device-events", wire(t, object{"type": "device.revoked", "deviceId": id(2), "grantRevision": 2}), http.Header{"Tmt-Device-Event": {"1"}}, 200)
	if _, err := f.owner.FreshKey(t.Context(), id(1)); err != nil {
		t.Fatal(err)
	}
	f.signed(t) // Signed in the background, and that moves the list too.
	if err := f.owner.Store.RecordDisplay(t.Context(), cached.Pages[0], "stale", []string{id(99)}); !errors.Is(err, spacestore.ErrConflict) {
		t.Fatal("accepted stale title", err)
	}
	if next := read(); next.Token == first.Token {
		t.Fatal("unchanged list after rotation")
	}
	if got := spacestore.DisplayTitle(" \tA\u202e  B\u2067 C "); got != "A B C" {
		t.Fatal(got)
	}
}

func TestSocketUsageAndCLICompactionAgree(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 2)
	conn := f.dial(t, 2)
	f.send(t, conn, "usage", object{})
	u := receive(t, conn, "usageresult")["usage"].(object)
	if u["updates"].(float64) < 1 || u["updateLimit"] != float64(200) {
		t.Fatal("wrong page usage", u)
	}
	f.send(t, conn, "compact", object{})
	r := receive(t, conn, "compactresult")["report"].(object)
	if r["compacted"] != true || r["after"].(object)["updates"] != float64(0) {
		t.Fatal("no checkpoint", r)
	}
	exe, err := os.Executable()
	must(t, err)
	again, err := Compact(t.Context(), f.root, exe, id(1))
	must(t, err)
	if again["skipped"] != "nothing-to-combine" || again["sourceSha256"] != r["sourceSha256"] {
		t.Fatal("non-idempotent", again)
	}
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	if v.Content["html"] != "first" {
		t.Fatal("compact changed source")
	}
}

func TestWorkNumbersOnlyReturnIssuedLabelsForRequestedBlocks(t *testing.T) {
	f := start(t)
	ctx := t.Context()
	const path = "/api/work-numbers"
	owner := device(t, 2)
	request := func(blocks []string) []byte { return wire(t, object{"pageId": id(1), "blocks": blocks}) }
	read := func(blocks ...string) map[string]string {
		t.Helper()
		var response struct {
			Page    string            `json:"pageId"`
			Numbers map[string]string `json:"numbers"`
		}
		must(t, json.Unmarshal(f.request(t, "POST", path, request(blocks), owner, 200), &response))
		if response.Page != id(1) || response.Numbers == nil {
			t.Fatalf("response = %+v", response)
		}
		return response.Numbers
	}
	f.request(t, "POST", path, request([]string{id(7)}), nil, 403)
	f.request(t, "POST", path, request([]string{id(7)}), owner, 400)
	body := wire(t, Management{Space: f.Space(), Page: id(1), Revision: "1", ID: id(33), Operation: "page.create", Payload: encode(wire(t, Create{Page: id(1), Title: "Board", PageType: "blocks"}))})
	f.request(t, "POST", ManagementPath, body, nil, 200)
	for _, bad := range [][]string{nil, {"unknown"}, {id(7), id(7)}} {
		f.request(t, "POST", path, request(bad), owner, 400)
	}
	if numbers := read(id(7), id(8)); len(numbers) != 0 {
		t.Fatal("lookup allocated labels", numbers)
	}
	exe, err := os.Executable()
	must(t, err)
	_, err = Edit(ctx, f.root, exe, id(1), id(35), func(*page.View) (pagedecoder.ContentEdit, error) {
		ops := []any{object{"op": "insert", "id": id(8), "type": "todo", "text": "first", "props": object{"assignee": "Release reviewer", "checked": true}}, object{"op": "insert", "id": id(7), "type": "todo", "text": "second", "after": id(8)}, object{"op": "insert", "id": id(9), "type": "paragraph", "text": "not numbered"}}
		return pagedecoder.ContentEdit{Structured: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": ops}}}, nil
	})
	must(t, err)
	catalog := settle(func() (c spacestore.Catalog) {
		must(t, json.Unmarshal(f.request(t, "GET", "/api/pages", nil, owner, 200), &c))
		return c
	}, func(c spacestore.Catalog) bool { return len(c.Pages) == 1 && len(c.Pages[0].Summary) > 0 })
	if len(catalog.Pages) != 1 || catalog.Pages[0].WorkNumber != "W-1" {
		t.Fatalf("catalog: %+v", catalog.Pages)
	}
	var summary struct {
		Todos []struct {
			ID, Number, Text, Assignee string
			Checked                    bool
		}
		TodoCount struct{ Done, Total int }
	}
	must(t, json.Unmarshal(catalog.Pages[0].Summary, &summary))
	if summary.TodoCount.Total != 2 || summary.TodoCount.Done != 1 || len(summary.Todos) != 2 {
		t.Fatalf("summary: %s", catalog.Pages[0].Summary)
	}
	first, second := summary.Todos[0], summary.Todos[1]
	if first.ID != id(8) || first.Number != "W-2" || first.Text != "first" || first.Assignee != "Release reviewer" || !first.Checked || second.ID != id(7) || second.Number != "W-3" || second.Checked {
		t.Fatal(summary)
	}
	var cached spacestore.Catalog
	must(t, json.Unmarshal(f.request(t, "GET", "/api/pages", nil, owner, 200), &cached))
	if !bytes.Equal(catalog.Pages[0].Summary, cached.Pages[0].Summary) {
		t.Fatal("cached projection changed")
	}
	if got := read(id(7), id(9)); len(got) != 1 || got[id(7)] != "W-3" {
		t.Fatal("wrong subset", got)
	}
	if got := read(id(8), id(7)); len(got) != 2 || got[id(8)] != "W-2" || got[id(7)] != "W-3" {
		t.Fatal("unstable numbers", got)
	}
	many := make([]string, 2049)
	for i := range many {
		many[i] = id(i + 1)
	}
	if got := read(many[:2048]...); len(got) != 2 {
		t.Fatal(got)
	}
	f.request(t, "POST", path, request(many), owner, 400)
	// No page-list request follows this live edit. Request the new to-dos
	// out of order, along with an ID that the page never published.
	_, err = Edit(ctx, f.root, exe, id(1), id(36), func(*page.View) (pagedecoder.ContentEdit, error) {
		ops := []any{object{"op": "insert", "id": id(11), "type": "todo", "text": "third", "after": id(7)}, object{"op": "insert", "id": id(12), "type": "todo", "text": "fourth", "after": id(11)}}
		return pagedecoder.ContentEdit{Structured: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": ops}}}, nil
	})
	must(t, err)
	if got := read(id(12), id(10), id(11)); len(got) != 2 || got[id(11)] != "W-4" || got[id(12)] != "W-5" {
		t.Fatal("live labels", got)
	}

}

func TestTemplateListingFoldsOwnerMetadataAndResolvesDefaults(t *testing.T) {
	f := start(t)
	ctx := t.Context()
	const path = "/api/templates"
	f.request(t, "GET", path, nil, nil, 403)
	read := func() TemplateListing {
		t.Helper()
		data := f.request(t, "GET", path, nil, device(t, 2), 200)
		var got TemplateListing
		must(t, strict(data, &got))
		if bytes.Contains(data, []byte("secret body")) {
			t.Fatal("source disclosed")
		}
		return got
	}
	if got := read(); len(got.Templates) != 6 || got.Default != "starter" || !got.Templates[0].Default || got.Templates[4].Layout != "full" {
		t.Fatalf("compiled templates: %+v", got)
	}
	f.writer.Lock()
	err := f.owner.Create(ctx, id(1), f.local, object{"html": "secret body", "meta": object{"title": "Master", "template": object{"name": "weekly", "description": "Brief"}, "originalAuthor": "Beta"}})
	if err == nil {
		err = f.owner.Create(ctx, id(2), f.local, object{"html": "copy", "meta": object{"title": "Instance", "fromTemplate": object{"name": "weekly"}}})
	}
	f.writer.Unlock()
	must(t, err)
	setting := func(value string) {
		must(t, os.WriteFile(f.root+"/colab/settings.json", wire(t, object{"defaultTemplate": value}), 0600))
	}
	setting(id(1))
	got := read()
	want := TemplateRow{Name: "weekly", ID: id(1), Source: "space", Layout: "freeform", Summary: "Brief", Author: "Beta", Default: true, UsedBy: 1}
	if len(got.Templates) != 7 || got.Templates[6] != want || got.Default != "weekly" || got.Templates[0].Default {
		t.Fatalf("user templates: %+v", got)
	}
	setting("gone")
	if got := read(); got.Default != "starter" || got.Gone != "gone" {
		t.Fatalf("missing default: %+v", got)
	}
	setting("weekly")
	f.writer.Lock()
	err = f.owner.Create(ctx, id(3), f.local, object{"html": "second", "meta": object{"title": "Other", "template": object{"name": "weekly", "description": "Second"}}})
	f.writer.Unlock()
	must(t, err)
	f.request(t, "GET", path, nil, device(t, 2), 503)
	setting("review")
	if got := read(); len(got.Templates) != 8 || got.Default != "review" || got.Templates[6].ID != id(1) || got.Templates[7].ID != id(3) {
		t.Fatalf("ambiguous rows: %+v", got)
	}
}

func TestStructuredSyncCommitsAndRecoversNegotiatedPosition(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	c := f.dial(t, 4, "colab-commit-position-v1")
	observer := f.dial(t, 4)
	f.hello(t, observer, 4)
	read := func() *page.View {
		t.Helper()
		f.writer.Lock()
		defer f.writer.Unlock()
		v, err := f.owner.Read(t.Context(), id(1))
		must(t, err)
		return v
	}
	original := read().Revision
	meta := func(n int, rev, action string, body object) object {
		t.Helper()
		f.send(t, c, "metadata", object{"operationId": id(n), "expectedRevision": rev, "action": action, "body": body})
		return receive(t, c, "metadataresult")
	}
	title := meta(60, original, "page.title", object{"title": "Edited"})
	if title["state"] != "committed" || title["appliedThrough"] != nil || read().Content["meta"].(object)["title"] != "Edited" {
		t.Fatal(title)
	}
	receive(t, observer, "broadcast")
	if stale := meta(61, original, "page.title", object{"title": "Stale"}); stale["code"] != "COLAB_STALE_BASE" || read().Revision != title["revision"] {
		t.Fatal(stale)
	}
	converted := meta(62, title["revision"].(string), "page.convert", object{})
	if converted["state"] != "committed" {
		t.Fatal(converted)
	}
	receive(t, observer, "broadcast")
	batch := object{"operationId": id(63), "ops": []any{object{"op": "insert", "type": "heading", "id": id(70), "text": "Draft", "props": object{"level": 2}}}}
	f.send(t, c, "blocks", batch)
	result := receive(t, c, "blocksresult")
	if result["state"] != "committed" {
		t.Fatal(result)
	}
	receipt := result["receipt"].(object)
	if len(receipt["ops"].([]any)) != 1 || receipt["ops"].([]any)[0].(object)["id"] != id(70) || len(receipt["droppedHunks"].([]any)) != 0 {
		t.Fatal(receipt)
	}
	through := result["appliedThrough"].(object)
	msg := receive(t, observer, "broadcast")
	if through["streamId"] != msg["streamId"] || through["seq"] != msg["seq"] {
		t.Fatal("missing commit position", result, msg)
	}
	f.send(t, c, "blocks", batch)
	retry := receive(t, c, "blocksresult")
	if retry["revision"] != result["revision"] || retry["state"] != "committed" {
		t.Fatal("retry", retry)
	}
	f.send(t, c, "savestatus", object{"operationId": id(63)})
	recovered := receive(t, c, "saveresult")
	if recovered["appliedThrough"].(object)["seq"] != through["seq"] {
		t.Fatal("lost commit position", recovered)
	}
	f.send(t, observer, "savestatus", object{"operationId": id(63)})
	older := receive(t, observer, "saveresult")
	if older["appliedThrough"] != nil || older["revision"] != result["revision"] {
		t.Fatal("unexpected legacy response", older)
	}
	v := read()
	if v.Revision != result["revision"] || v.Content["blocks"].(object)[id(70)].(object)["text"].(object)["s"] != "Draft" {
		t.Fatal("block not persisted")
	}
	// A concurrent edit changed the same character. Return the refused
	// fragment even if none of the incoming text was applied.
	f.send(t, c, "blocks", object{"operationId": id(65), "ops": []any{object{"op": "text", "id": id(70), "base": "Dxaft", "set": "Dyaft"}}})
	unchanged := receive(t, c, "blocksresult")
	if unchanged["state"] != "unchanged" || unchanged["revision"] != v.Revision {
		t.Fatal(unchanged)
	}
	dropped := unchanged["receipt"].(object)["droppedHunks"].([]any)
	if len(dropped) != 1 || dropped[0].(object)["text"] != "y" || dropped[0].(object)["id"] != id(70) {
		t.Fatal(dropped)
	}
	f.send(t, c, "metadata", object{"operationId": id(66), "expectedRevision": v.Revision, "action": "page.set", "body": object{"agent": nil}})
	if receive(t, c, "error")["code"] != "INVALID" || read().Revision != v.Revision {
		t.Fatal("browser modified agent binding")
	}
	f.send(t, c, "work", object{"operationId": id(64), "action": "summary.set", "body": object{"line1": "Started", "line2": "Review"}})
	if work := receive(t, c, "workresult"); work["state"] != "committed" {
		t.Fatal(work)
	}
	if read().Content["meta"].(object)["work"].(object)["summary"].(object)["line1"] != "Started" {
		t.Fatal("work summary lost")
	}
}

func TestMetadataIdentitySelection(t *testing.T) {
	core := t.TempDir() + "/core"
	must(t, os.WriteFile(core, []byte(fmt.Sprintf(`#!/bin/sh
case "$*" in
"identity show --json -- reviewer") echo '{"identity":{"id":"%s","name":"Reviewer"}}' ;;
"identity show --json -- unknown") echo '{"error":{"code":"NAME_NOT_FOUND"}}'; exit 1 ;;
*) exit 1 ;;
esac
`, id(84))), 0700))
	f := startWithCore(t, core)
	f.create(t)
	f.register(t, 4)
	c := f.dial(t, 4)
	read := func() *page.View {
		t.Helper()
		f.writer.Lock()
		defer f.writer.Unlock()
		v, err := f.owner.Read(t.Context(), id(1))
		must(t, err)
		return v
	}
	rev := read().Revision
	meta := func(n int, action string, body object) object {
		t.Helper()
		f.send(t, c, "metadata", object{"operationId": id(n), "expectedRevision": rev, "action": action, "body": body})
		return receive(t, c, "metadataresult")
	}
	for selector, code := range map[string]string{"unknown": "COLAB_IDENTITY_UNKNOWN", id(85): "COLAB_IDENTITY_UNVERIFIED"} {
		result := meta(80, "page.set", object{"owner": selector})
		if result["code"] != code || read().Revision != rev {
			t.Fatal(result)
		}
	}
	result := meta(81, "page.set", object{"owner": "reviewer"})
	if result["state"] != "committed" {
		t.Fatal(result)
	}
	owner := read().Content["meta"].(object)["owner"].(object)
	if owner["id"] != id(84) || owner["name"] != "Reviewer" {
		t.Fatal(owner)
	}
	must(t, os.Remove(core))
	if retry := meta(81, "page.set", object{"owner": "reviewer"}); retry["revision"] != result["revision"] || retry["state"] != "committed" {
		t.Fatal(retry)
	}
	rev = read().Revision
	// The owner's own tab from before #9439: an answer with the next step, and no write.
	creator := meta(82, "creator.set", object{"agent": owner})
	if creator["state"] != "rejected" || creator["message"] != creatorGone || read().Revision != rev {
		t.Fatal(creator)
	}
}

func TestStructuredSelectionRejectsInjectedFields(t *testing.T) {
	for action, bodies := range map[string][]object{
		"page.set":       {{"agent": nil}, {"owner": object{"id": id(3), "name": "label"}}, {"owner": " padded"}, {"owner": "a\nb"}},
		"question.agent": {{"id": id(3), "selector": nil}, {"id": id(3), "agent": object{}}, {"id": id(3), "selector": "recipient", "name": "label"}},
	} {
		for _, body := range bodies {
			if _, err := structuredEdit(frame{Type: "metadata", Expected: "rev", Action: action, Body: wire(t, body)}); err == nil {
				t.Fatalf("accepted %s %v", action, body)
			}
		}
	}
}

func TestTemplateClearResetsDefaultOnlyAfterCommit(t *testing.T) {
	f := start(t)
	f.writer.Lock()
	err := f.owner.Create(t.Context(), id(1), f.local, object{"html": "keep this", "meta": object{"title": "Planning", "template": object{"name": "weekly", "description": "Brief"}}})
	f.writer.Unlock()
	must(t, err)
	read := func() *page.View {
		t.Helper()
		f.writer.Lock()
		defer f.writer.Unlock()
		v, err := f.owner.Read(t.Context(), id(1))
		must(t, err)
		return v
	}
	original := read()
	settings := f.root + "/colab/settings.json"
	must(t, os.WriteFile(settings, wire(t, object{"open": false, "unrelated": "preserve"}), 0600))
	row, err := FindTemplate(t.Context(), f.root, f.exe, "weekly")
	must(t, err)
	_, err = SetDefaultTemplate(t.Context(), f.root, row, false)
	must(t, err)
	f.register(t, 4)
	c := f.dial(t, 4)
	clear := func(op int, expected string) object {
		t.Helper()
		f.send(t, c, "metadata", object{"operationId": id(op), "expectedRevision": expected, "action": "template.clear", "body": object{}})
		return receive(t, c, "metadataresult")
	}
	if result := clear(72, "stale"); result["code"] != "COLAB_STALE_BASE" || defaultTemplate(f.root) != id(1) {
		t.Fatal(result)
	}
	if result := clear(73, original.Revision); result["state"] != "committed" {
		t.Fatal(result)
	}
	after := read()
	if after.Content["html"] != "keep this" || after.Content["meta"].(object)["template"] != nil || after.Revision == original.Revision {
		t.Fatal(after.Content)
	}
	raw, err := os.ReadFile(settings)
	must(t, err)
	var stored object
	must(t, json.Unmarshal(raw, &stored))
	if stored["open"] != false || stored["unrelated"] != "preserve" || len(stored) != 2 {
		t.Fatal(stored)
	}
	if result := clear(74, after.Revision); result["code"] != "COLAB_TEMPLATE_UNKNOWN" {
		t.Fatal(result)
	}
}

func TestABrowserSavesAPageAsATemplate(t *testing.T) {
	f := start(t)
	create := func(page int, content object) {
		t.Helper()
		f.writer.Lock()
		defer f.writer.Unlock()
		must(t, f.owner.Create(t.Context(), id(page), f.local, content))
	}
	layout := func(title string) object { return object{"title": title, "layout": "column"} }
	taken := layout("Other")
	taken["template"] = object{"name": "weekly", "description": "Brief"}
	create(1, object{"html": "<p>keep this</p>", "meta": layout("Planning")})
	create(2, object{"html": "<p>other</p>", "meta": taken})
	read := func() *page.View {
		t.Helper()
		f.writer.Lock()
		defer f.writer.Unlock()
		v, err := f.owner.Read(t.Context(), id(1))
		must(t, err)
		return v
	}
	f.register(t, 4)
	c := f.dial(t, 4)
	op := 70
	set := func(body object) object {
		t.Helper()
		op++
		f.send(t, c, "metadata", object{"operationId": id(op), "expectedRevision": read().Revision, "action": "template.set", "body": body})
		return receive(t, c, "metadataresult")
	}
	for _, tc := range []struct{ name, description, code string }{
		{"weekly", "", "NAME_TAKEN"},
		{"board", "", "NAME_RESERVED"},
		{"New", "", "NAME_INVALID"},
		{"plan", " blank", "DESCRIPTION_INVALID"},
	} {
		if got := set(object{"name": tc.name, "description": tc.description}); got["state"] != "rejected" || got["code"] != "COLAB_TEMPLATE_"+tc.code {
			t.Fatal(tc, got)
		}
	}
	mark := func() object {
		t.Helper()
		v, _ := read().Content["meta"].(object)["template"].(object)
		return v
	}
	if mark() != nil {
		t.Fatal(mark())
	}
	for _, tc := range []struct {
		body, want object
		state      string
	}{
		{object{"name": "plan"}, object{"name": "plan", "description": "Planning"}, "committed"},
		{object{"name": "plan", "description": "Planning"}, object{"name": "plan", "description": "Planning"}, "unchanged"},
		{object{"name": "monthly", "description": "Each month"}, object{"name": "monthly", "description": "Each month"}, "committed"},
		{object{"name": "monthly", "description": ""}, object{"name": "monthly", "description": ""}, "committed"},
	} {
		if got := set(tc.body); got["state"] != tc.state || !reflect.DeepEqual(mark(), tc.want) {
			t.Fatal(tc, got, mark())
		}
	}
	if read().Content["html"] != "<p>keep this</p>" {
		t.Fatal(read().Content)
	}
	row, err := FindTemplate(t.Context(), f.root, f.exe, "monthly")
	if err != nil || row.ID != id(1) {
		t.Fatal(row, err)
	}
	// An edit sent again keeps its outcome when another page has the name by then.
	first := object{"operationId": id(88), "expectedRevision": read().Revision, "action": "template.set", "body": object{"name": "plan"}}
	f.send(t, c, "metadata", first)
	if got := receive(t, c, "metadataresult"); got["state"] != "committed" {
		t.Fatal(got)
	}
	if got := set(object{"name": "monday"}); got["state"] != "committed" {
		t.Fatal(got)
	}
	_, err = SaveTemplate(t.Context(), f.root, f.exe, id(2), id(91), "plan", nil)
	must(t, err)
	f.send(t, c, "metadata", first)
	if got := receive(t, c, "metadataresult"); got["state"] != "committed" || mark()["name"] != "monday" {
		t.Fatal(got, mark())
	}
	// The command line and the browser take the same two locks in the same order.
	saved := make(chan error, 1)
	go func() {
		_, err := SaveTemplate(context.Background(), f.root, f.exe, id(2), id(90), "yearly", nil)
		saved <- err
	}()
	if got := set(object{"name": "quarterly"}); got["state"] != "committed" || mark()["name"] != "quarterly" {
		t.Fatal(got, mark())
	}
	must(t, <-saved)
	row, err = FindTemplate(t.Context(), f.root, f.exe, "yearly")
	if err != nil || row.ID != id(2) {
		t.Fatal(row, err)
	}
}

func TestSubpageCreationAndReplay(t *testing.T) {
	if got := workID("subpage-batch-entry", strings.Repeat("s", 43), "60000000-0000-4000-8000-000000000001:0"); got != "be0edf8b-8d0d-4bbe-8f7a-2eeecd051262" {
		t.Fatal(got)
	}
	f := start(t)
	f.create(t)
	f.register(t, 4)
	c := f.dial(t, 4)
	work := func(n int, action string, body object) object {
		t.Helper()
		f.send(t, c, "work", object{"operationId": id(n), "action": "subpage." + action, "body": body})
		return receive(t, c, "workresult")
	}
	read := func(key string) *page.View {
		t.Helper()
		f.writer.Lock()
		defer f.writer.Unlock()
		v, err := f.owner.Read(t.Context(), key)
		must(t, err)
		return v
	}
	invalid := work(80, "createBatch", object{"titles": []string{"One", " "}})
	catalog, err := f.Catalog(t.Context())
	must(t, err)
	if invalid["state"] != "rejected" || len(catalog.Pages) != 1 {
		t.Fatal(invalid, catalog)
	}
	f.hello(t, c, 4)
	created := work(81, "create", object{"title": " A & B ", "format": "html"})
	receive(t, c, "broadcast")
	child := childID(f.Space(), id(81))
	if created["state"] != "committed" || created["childPage"] != child || read(child).Content["meta"].(object)["layout"] != "column" || read(child).Content["html"] != "<h1>A &amp; B</h1>\n" {
		t.Fatal(created)
	}
	f.send(t, c, "savestatus", object{"operationId": id(81)})
	if status := receive(t, c, "saveresult"); status["childPage"] != child || status["revision"] != created["revision"] {
		t.Fatal(status)
	}
	if detached := work(82, "detach", object{"pageId": child}); detached["state"] != "committed" {
		t.Fatal(detached)
	}
	receive(t, c, "broadcast")
	if replay := work(81, "create", object{"title": "Again"}); replay["childPage"] != child || replay["revision"] != created["revision"] {
		t.Fatal(replay)
	}
	c = f.dial(t, 4)
	f.hello(t, c, 4)
	for attempt := range 2 {
		f.send(t, c, "work", object{"operationId": id(83), "action": "subpage.createBatch", "body": object{"titles": []string{"One", "Two"}}})
		// The tab that asked hears the one update that lists both pages and stays subscribed.
		if attempt == 0 {
			receive(t, c, "broadcast")
		}
		batch := receive(t, c, "workresult")
		if batch["state"] != "committed" || batch["nextIndex"] != float64(2) {
			t.Fatal(batch)
		}
		order := read(id(1)).Content["meta"].(object)["work"].(object)["order"].([]any)
		if len(order) != 2 {
			t.Fatal(order)
		}
		for i, entry := range batch["entries"].([]any) {
			key := entry.(object)["childPage"].(string)
			meta := read(key).Content["meta"].(object)
			if order[i] != key || meta["pageType"] != "blocks" || meta["title"] != []string{"One", "Two"}[i] {
				t.Fatal(meta, order)
			}
		}
	}
	catalog, err = f.Catalog(t.Context())
	must(t, err)
	if len(catalog.Pages) != 4 {
		t.Fatal(catalog)
	}
}

func TestWorkGraphRefusals(t *testing.T) {
	healthy := workGraph{id(1): {children: []any{id(2)}, title: "Plan"}, id(2): {children: []any{id(5)}}, id(3): {}, id(5): {}, id(6): {shell: true}}
	conflicting := workGraph{id(1): {children: []any{id(2)}}, id(2): {}, id(3): {children: []any{id(2)}}, id(5): {}}
	looped := workGraph{id(1): {children: []any{id(2)}}, id(2): {children: []any{id(1)}}, id(5): {}}
	for _, c := range []struct {
		name          string
		graph         workGraph
		parent, child string
		create        bool
		reason, says  string // both empty: taken
	}{
		{"a page alone", healthy, id(2), id(3), false, "", ""},
		{"a new page", healthy, id(2), id(4), true, "", ""},
		{"itself", healthy, id(1), id(1), false, "cycle", "its own sub-page"},
		{"no page", healthy, id(1), id(4), false, "unavailable", "not in this space"},
		{"another parent", healthy, id(3), id(2), false, "second-parent", "another page"},
		{"another parent and a loop", healthy, id(5), id(2), false, "second-parent", "another page"},
		{"a page above", healthy, id(5), id(1), false, "cycle", "a loop"},
		{"listed here already", healthy, id(1), id(2), false, "", "of this page"},
		{"a page that takes none", healthy, id(6), id(3), false, "", "cannot have"},
		{"two parents already", conflicting, id(1), id(5), false, "invalid-hierarchy", "Detach one"},
		{"a loop already", looped, id(1), id(4), true, "invalid-hierarchy", "Detach one"},
	} {
		got := c.graph.attachRefusal(c.parent, c.child, c.create)
		if c.says == "" {
			if got != nil {
				t.Errorf("%s: %v", c.name, got)
			}
			continue
		}
		if got == nil || got.Reason != c.reason || !strings.Contains(got.Error(), c.says) || !errors.Is(got, ErrLinkRefused) {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	if got := healthy.attachRefusal(id(3), id(2), false); got.Parent != id(1) || got.ParentTitle != "Plan" || got.Child != id(2) {
		t.Errorf("%+v", got)
	}
}

// The browser is told why, and by title which page has the sub-page.
func TestARefusedSubpageSaysWhy(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	for _, n := range []int{2, 3} {
		must(t, f.owner.Create(t.Context(), id(n), f.local, object{"html": "", "meta": object{"title": "Page " + strconv.Itoa(n), "pageType": "blocks"}, "blocks": object{}}))
	}
	attach := func(parent, child string) error {
		_, err := Edit(t.Context(), f.root, f.exe, parent, pagemodel.NewGeneratedID(), func(*page.View) (pagedecoder.ContentEdit, error) {
			return pagedecoder.ContentEdit{Structured: object{"kind": "work", "action": "subpage.attach", "body": object{"pageId": child}}}, nil
		})
		return err
	}
	must(t, attach(id(2), id(3)))
	must(t, attach(id(3), id(1)))
	c := f.dial(t, 4)
	for n, want := range []struct{ child, reason, message string }{
		{id(3), "second-parent", "It is already a sub-page of “Page 2”. Detach it there first."},
		{id(2), "cycle", "This page is below that page, so attaching it here would make a loop."},
		{id(9), "unavailable", "That page is not in this space, or it cannot be read now."},
	} {
		f.send(t, c, "work", object{"operationId": id(80 + n), "action": "subpage.attach", "body": object{"pageId": want.child}})
		got := receive(t, c, "workresult")
		if got["state"] != "rejected" || got["code"] != "COLAB_LINK_REFUSED" || got["reason"] != want.reason || got["message"] != want.message {
			t.Errorf("%v", got)
		}
	}
	// A member who may have no access to the other page does not read its title.
	member := &peer{server: f.Server, device: spacestore.DeviceContext{MemberID: id(50)}}
	refused := &LinkRefused{Reason: "second-parent", ParentTitle: "Page 2", message: "of another page"}
	if got := member.linkRejected(frame{}, refused); got["message"] != "of another page" {
		t.Errorf("%v", got)
	}
}

func TestCatchupCreditRequiresAnAdmittedAck(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	c := f.dial(t, 4)
	for n := range 8 {
		f.send(t, c, "work", object{"operationId": id(100 + n), "action": "subpage.create", "body": object{"title": "Page"}})
		if result := receive(t, c, "workresult"); result["state"] != "committed" {
			t.Fatal(result)
		}
	}
	f.send(t, c, "hello", object{"device": id(4), "membershipRevision": "0", "cursors": []any{}})
	for range 8 {
		if receive(t, c, "catchup")["more"] != true {
			t.Fatal("expected more history")
		}
	}
	// A malformed cursor must fail before the ninth frame is released.
	f.send(t, c, "ack", object{"cursors": []any{object{"streamId": "invalid"}}})
	if got := receive(t, c, "error"); got["code"] != "INVALID" {
		t.Fatal(got)
	}
	// A tab withholding ACKs must not block a concurrent write. It gets the
	// rest of its snapshot first, and then what was written meanwhile (#8348).
	stalled := f.dial(t, 4)
	f.send(t, stalled, "hello", object{"device": id(4), "membershipRevision": "0", "cursors": []any{}})
	for range 8 {
		receive(t, stalled, "catchup")
	}
	writer := f.dial(t, 4)
	f.send(t, writer, "work", object{"operationId": id(89), "action": "summary.set", "body": object{"line1": "Started", "line2": "Review"}})
	if result := receive(t, writer, "workresult"); result["state"] != "committed" {
		t.Fatal(result)
	}
	var snapshot []byte
	for more := true; more; {
		f.send(t, stalled, "ack", object{"cursors": []any{}})
		out := receive(t, stalled, "catchup")
		more = out["more"] == true
		snapshot = append(snapshot, wire(t, out)...)
	}
	for range 7 {
		f.send(t, stalled, "ack", object{"cursors": []any{}})
	}
	written := receive(t, stalled, "broadcast")
	reopened := f.dial(t, 4)
	all := f.hello(t, reopened, 4)
	if len(all) != 10 || all[9]["envelopeHash"] != written["envelopeHash"] {
		t.Fatal("incomplete catchup", len(all), written["envelopeHash"])
	}
	// It comes once: not in the snapshot too, and not again before the next write.
	if strings.Contains(string(snapshot), written["envelopeHash"].(string)) {
		t.Fatal("the snapshot has what was written after it")
	}
	f.send(t, writer, "work", object{"operationId": id(88), "action": "summary.set", "body": object{"line1": "Done", "line2": "Review"}})
	if next := receive(t, stalled, "broadcast"); next["envelopeHash"] == written["envelopeHash"] {
		t.Fatal("told twice")
	}
}

// What a tab may miss while it catches up is bounded: one that never answers
// starts over instead of filling the serve's memory.
func TestATabThatFallsTooFarBehindStartsOver(t *testing.T) {
	p := &peer{server: &Server{}, scope: scope{"s", "p", "1"}, catching: true}
	p.server.peers = map[*peer]bool{p: true}
	for range lateTells + 5 {
		p.server.toPage(t.Context(), p.scope, 1, func(context.Context, *peer) { t.Error("told before it caught up") })
	}
	if !p.tooLate() || len(p.late.tell) != 0 {
		t.Fatal(len(p.late.tell))
	}
}

func TestPublicRuntimeUsesCurrentJavaScriptChunks(t *testing.T) {
	body := []byte("runtime")
	hash := sha256.Sum256(body)
	route := func(name, ext string) string {
		return fmt.Sprintf("/assets/colab-runtime-%s-%x.%s", name, hash[:8], ext)
	}
	if !publicAsset(route("ui", "js"), body) || publicAsset(route("ui", "js"), []byte("different")) {
		t.Fatal("UI chunk digest mismatch")
	}
	for _, path := range []string{route("ui", "wasm"), route("terminal", "js"), route("terminal", "wasm")} {
		if publicAsset(path, body) {
			t.Fatal("unexpected public runtime asset", path)
		}
	}
	if types[".wasm"] != "" {
		t.Fatal("unexpected WASM content type")
	}
}

// The client starts the next batch as soon as the first receipt arrives.
func TestBatchesKeepTheRequesterSubscribed(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	c := f.dial(t, 4)
	f.hello(t, c, 4)
	for n, title := range map[int]string{91: "First", 92: "Second"} {
		f.send(t, c, "work", object{"operationId": id(n), "action": "subpage.createBatch", "body": object{"titles": []string{title}, "format": "html"}})
	}
	for range 2 {
		receive(t, c, "broadcast")
		if got := receive(t, c, "workresult"); got["state"] != "committed" || got["nextIndex"] != float64(1) {
			t.Fatal(got)
		}
	}
	// The broadcasts carried everything a fresh tab reads.
	if updates := f.hello(t, f.dial(t, 4), 4); len(updates) != 3 {
		t.Fatalf("wrong update count %d", len(updates))
	}
}

func TestEditorSaveHunksAndConflicts(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	c := f.dial(t, 4)
	save := func(n int, base, draft string, hunks ...object) object {
		t.Helper()
		f.send(t, c, "save", object{"operationId": id(n), "baseSha256": digest([]byte(base)), "sourceSha256": digest([]byte(draft)), "source": encode([]byte(draft)), "hunks": hunks})
		return receive(t, c, "saveresult")
	}
	first := save(81, "first", "other\nfirst\nend", object{"oldStart": 1, "old": "first", "new": "other\nfirst\nend"})
	if first["state"] != "committed" || first["merged"] != nil {
		t.Fatal(first)
	}
	merged := save(82, "first", "second", object{"oldStart": 1, "old": "first", "new": "second"})
	want := "other\nsecond\nend"
	if merged["state"] != "committed" || merged["merged"] != true || merged["sourceSha256"] != digest([]byte(want)) {
		t.Fatal(merged)
	}
	conflict := save(83, "first", "third", object{"oldStart": 1, "old": "first", "new": "third"}, object{"oldStart": 3, "old": "end", "new": ""})
	if conflict["state"] != "rejected" || conflict["code"] != "COLAB_PATCH_CONFLICT" {
		t.Fatal(conflict)
	}
	if ids := conflict["conflicts"].([]any); len(ids) != 1 || ids[0] != float64(0) {
		t.Fatal(conflict)
	}
	f.writer.Lock()
	defer f.writer.Unlock()
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	if v.Content["html"] != want || v.Revision != merged["revision"] {
		t.Fatal("partial write on conflict")
	}
}

func TestEditorSaveHunkPlacement(t *testing.T) {
	replacement, empty := "changed", ""
	source := "α\nα\nβ\n"
	got, conflicts := mergeHunks(source, []saveHunk{{3, "β\n", &empty}, {2, "α", &replacement}})
	if got != "α\nchanged\n" || len(conflicts) != 0 {
		t.Fatal(got, conflicts)
	}
	got, conflicts = mergeHunks(source, []saveHunk{{3, "α", &empty}, {2, "α\nβ", &empty}, {3, "β", &empty}})
	if got != "" || len(conflicts) != 2 || conflicts[0] != 0 || conflicts[1] != 2 {
		t.Fatal(got, conflicts)
	}
	if (saveHunk{1, "α", &empty}).place("xα") != -1 {
		t.Fatal("matched a partial line")
	}
}

func TestEditorSaveHunkValidation(t *testing.T) {
	f := start(t)
	msg := object{"type": "save", "version": 1, "space": f.Space(), "page": id(1), "epoch": "1", "operationId": id(2), "baseSha256": digest([]byte("a")), "sourceSha256": digest(nil), "source": ""}
	valid := object{"oldStart": 1, "old": "a", "new": ""}
	msg["attachments"] = object{"remove": []string{id(9)}}
	frame, err := parseFrame(wire(t, msg))
	must(t, err)
	if frame.Attachments == nil {
		t.Fatal("attachment change lost")
	}
	msg["hunks"] = []object{valid}
	if _, err := parseFrame(wire(t, msg)); err == nil {
		t.Fatal("accepted merge with source-bound attachments")
	}
	delete(msg, "attachments")
	_, err = parseFrame(wire(t, msg))
	must(t, err)
	many := make([]object, 65)
	for i := range many {
		many[i] = valid
	}
	for i, bad := range []any{nil, []object{}, many, []object{{"oldStart": 0, "old": "a", "new": ""}}, []object{{"oldStart": 1, "old": "", "new": "x"}}, []object{{"oldStart": 1, "old": "a"}}, []object{{"oldStart": 1, "old": "a", "new": nil}}} {
		msg["hunks"] = bad
		if _, err := parseFrame(wire(t, msg)); err == nil {
			t.Fatalf("accepted invalid hunks %d", i)
		}
	}
}

func TestObjectRequestNeedsHelloAndRemoteOrigin(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	send := func(c *websocket.Conn, n int) {
		f.send(t, c, "object", object{"requestId": id(n), "request": object{"method": "config"}})
	}
	before := f.dial(t, 4)
	send(before, 50)
	if got := receive(t, before, "error"); got["code"] != "DENIED" {
		t.Fatal(got)
	}
	c := f.dial(t, 4)
	f.hello(t, c, 4)
	for _, n := range []int{51, 52} {
		send(c, n)
		got := receive(t, c, "object-result")
		if got["requestId"] != id(n) || got["result"].(object)["error"].(object)["code"] != "no-object-channel" {
			t.Fatal(got)
		}
	}
}

func TestUploadRechecksDocument(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	p := peer{server: f.Server}
	must(t, json.Unmarshal([]byte(device(t, 4).Get("Tmt-Device-Context")), &p.device))
	check := p.objectAuthority(scope{f.Space(), id(1), "1"})
	snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, id(1))
	must(t, err)
	base, err := snap.ContentRevision()
	must(t, err)
	d := pagemodel.AttachmentDescriptor{Space: f.Space(), Page: id(1), AuthorDevice: id(4), Epoch: "1", MembershipRevision: number(snap.Authority.Head.Revision), Source: pagemodel.AttachmentSource{Kind: "document", SourceDigest: fmt.Sprintf("%x", sha256.Sum256([]byte("first")))}}
	// A page opened before the base changed names the whole revision: refused, never attached.
	if _, err = check(t.Context(), objects.MethodBegin, d, snap.Revision); !errors.Is(err, objectchannel.ErrStale) {
		t.Fatal(err)
	}
	for _, method := range []objects.Method{objects.MethodBegin, objects.MethodPart, objects.MethodCommit, objects.MethodStatus} {
		f.comment(t, f.local, 60+int(method))
		_, err = check(t.Context(), method, d, base)
		must(t, err)
	}
	changed := d
	changed.Source.SourceDigest = strings.Repeat("0", 64)
	if _, err = check(t.Context(), objects.MethodStatus, changed, base); !errors.Is(err, objectchannel.ErrStale) {
		t.Fatal(err)
	}
	c := f.dial(t, 4)
	f.send(t, c, "save", object{"operationId": id(82), "source": encode([]byte("next")), "baseSha256": digest([]byte("first")), "sourceSha256": digest([]byte("next"))})
	if got := receive(t, c, "saveresult"); got["state"] != "committed" {
		t.Fatal(got)
	}
	if _, err = check(t.Context(), objects.MethodCommit, d, base); !errors.Is(err, objectchannel.ErrStale) {
		t.Fatal(err)
	}
}

func TestFreshHelloAfterRotationEstablishesMembershipAlongsideBaseline(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 2)
	f.register(t, 4)
	live := f.dial(t, 4)
	f.hello(t, live, 4)
	f.send(t, live, "usage", object{})
	receive(t, live, "usageresult")
	f.request(t, "POST", "/.tmt/remote/device-events", wire(t, object{"type": "device.revoked", "deviceId": id(2), "grantRevision": 2}), http.Header{"Tmt-Device-Event": {"1"}}, 200)
	// The signed statement reaches the open tab first, and the new key after it.
	if got := receive(t, live, "error"); got["code"] != "RESYNC_REQUIRED" || got["epoch"] != "1" {
		t.Fatal(got)
	}
	if _, err := f.owner.FreshKey(t.Context(), id(1)); err != nil {
		t.Fatal(err)
	}
	if got := receive(t, live, "error"); got["code"] != "STALE_EPOCH" || got["epoch"] != "1" {
		t.Fatal(got)
	}
	c := f.dial(t, 4)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	must(t, c.Write(ctx, websocket.MessageText, wire(t, object{"type": "hello", "version": 1, "space": f.Space(), "page": id(1), "epoch": "2", "device": id(4), "membershipRevision": "0", "cursors": []any{}})))
	first := receive(t, c, "catchup")
	membership := first["membershipHead"].(object)
	if first["baselineObject"] == nil || first["baseline"] == nil {
		t.Fatal("missing epoch baseline")
	}
	var head *pagemodel.StatementHead
	for _, statement := range membership["statements"].([]any) {
		raw, ok := pagemodel.Binary(statement.(string), 32<<10)
		if !ok {
			t.Fatal("invalid statement")
		}
		env, err := pagemodel.ParseStatementJSON(raw)
		must(t, err)
		verified, err := env.VerifyNext(f.Space(), f.owner.Key.OwnerPublic(), head)
		must(t, err)
		head = &verified.Head
	}
	if head == nil {
		t.Fatal("fresh browser cannot admit an empty first membership page")
	}
	if membership["more"] == false && (number(head.Revision) != membership["revision"] || encode(head.Hash[:]) != membership["statementHash"]) {
		t.Fatal("unverified membership head")
	}
}

// A single CLI publication can exceed the browser's entire receive window.
// Withhold credit for its first eight frames, then admit one frame at a time.
func TestWideLivePublicationPreservesSocketAndWireOrder(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	c := f.dial(t, 4)
	c.SetReadLimit(frameLimit)
	f.hello(t, c, 4)
	f.send(t, c, "usage", object{})
	receive(t, c, "usageresult")
	ack := func() { f.send(t, c, "ack", object{"cursors": []any{}}) }
	ack()
	var source strings.Builder
	for i := range 24576 {
		sum := sha256.Sum256([]byte(fmt.Sprint(i)))
		fmt.Fprintf(&source, "%x", sum)
	}
	// The serve combines this wide batch before the command returns.
	// Retain the signed entries as the oracle for the pre-compaction frames.
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	pub, err := f.owner.PrepareContent(t.Context(), v, f.local, id(71), pagedecoder.ContentEdit{Source: source.String()})
	must(t, err)
	body, err := pub.LocalWrite()
	must(t, err)
	done := make(chan error, 1)
	go func() {
		code, _, err := Post(t.Context(), f.root, local+"page-publish", body)
		if err == nil && code != 200 {
			err = fmt.Errorf("publish status %d", code)
		}
		done <- err
	}()
	var frames []object
	read := func() object {
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		_, raw, err := c.Read(ctx)
		must(t, err)
		var msg object
		must(t, json.Unmarshal(raw, &msg))
		return msg
	}
	for range frameWindow {
		frames = append(frames, read())
	}
	select {
	case err := <-done:
		must(t, err)
	case <-time.After(publicationWait):
		t.Fatal("stalled reader blocked publication")
	}
	f.hub.Lock()
	var pending int
	for p := range f.peers {
		p.output.Lock()
		pending = len(p.output.pending)
		p.output.Unlock()
	}
	f.hub.Unlock()
	if pending == 0 {
		t.Fatal("no backpressure on wide publication")
	}
	for range pending {
		ack()
		frames = append(frames, read())
	}
	for range frameWindow {
		ack()
	}
	snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, id(1))
	must(t, err)
	var job struct {
		SignedJob pagemodel.SignedJob
		Packet    string
	}
	must(t, json.Unmarshal(body, &job))
	packet, ok := pagemodel.Binary(job.Packet, job.SignedJob.Manifest.PacketBytes)
	if !ok {
		t.Fatal("invalid publication packet")
	}
	public := pagemodel.SigningPublicKey(f.local.Seed)
	updates, err := job.SignedJob.Verify(packet, public[:])
	must(t, err)
	for i, env := range updates {
		entry := job.SignedJob.Manifest.Entries[i]
		if len(frames) == 0 || frames[0]["type"] != "broadcast" || frames[0]["seq"] != entry.Seq || frames[0]["envelopeHash"] != entry.EnvelopeHash {
			t.Fatal("missing or reordered publication", entry.Seq)
		}
		envelope := frames[0]["envelope"]
		frames = frames[1:]
		data := env.Bytes()
		if len(data) <= chunkSize {
			if envelope != encode(data) {
				t.Fatal("changed inline envelope", entry.Seq)
			}
			continue
		}
		count := (len(data) + chunkSize - 1) / chunkSize
		for n := range count {
			if len(frames) == 0 || frames[0]["type"] != "chunk" || frames[0]["index"] != float64(n) || frames[0]["count"] != float64(count) || frames[0]["envelopeHash"] != entry.EnvelopeHash || frames[0]["objectId"] != envelope.(object)["objectId"] {
				t.Fatal("incorrect chunk", entry.Seq, n)
			}
			if frames[0]["bytes"] != encode(data[n*chunkSize:min((n+1)*chunkSize, len(data))]) {
				t.Fatal("changed bytes", entry.Seq, n)
			}
			frames = frames[1:]
		}
	}
	for _, ns := range []spacestore.Namespace{spacestore.Content, spacestore.Own} {
		cp, ok := snap.Streams[f.local.ID].Checkpoints[ns]
		if !ok || len(frames) == 0 || frames[0]["type"] != "checkpoint" || frames[0]["namespace"] != string(ns) || frames[0]["envelopeHash"] != encode(cp.Hash[:]) {
			t.Fatal("missing paired checkpoint notice", ns)
		}
		frames = frames[1:]
	}
	if len(frames) != 0 {
		t.Fatal("extra frames", len(frames))
	}
	f.send(t, c, "usage", object{})
	receive(t, c, "usageresult")
	v, err = f.owner.Read(t.Context(), id(1))
	must(t, err)
	if v.Content["html"] != source.String() {
		t.Fatal("publication changed the source")
	}
}

func TestBrowserSaveCombinesBeforeExactCapCLIFollowup(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	c := f.dial(t, 4)
	const limit = 2 << 20
	distinct := func(label string, n int) string {
		var b strings.Builder
		for i := 0; b.Len() < n; i++ {
			sum := sha256.Sum256([]byte(fmt.Sprintf("%s:%d", label, i)))
			fmt.Fprintf(&b, "%x", sum)
		}
		return "<p>" + b.String()[:n-7] + "</p>"
	}
	cli := func(source string, op int) {
		t.Helper()
		_, err := Edit(t.Context(), f.root, f.Server.exe, id(1), id(op), func(*page.View) (pagedecoder.ContentEdit, error) {
			return pagedecoder.ContentEdit{Source: source}, nil
		})
		must(t, err)
	}
	save := func(before, after string, op int) {
		t.Helper()
		hash := sha256.Sum256([]byte(after))
		ref := fmt.Sprintf("%x", hash)
		f.send(t, c, "save", object{"operationId": id(op), "baseSha256": digest([]byte(before)), "sourceSha256": encode(hash[:]), "source": object{"objectId": ref}})
		for i := 0; i*chunkSize < len(after); i++ {
			f.send(t, c, "chunk", object{"objectId": ref, "envelopeHash": encode(hash[:]), "count": (len(after) + chunkSize - 1) / chunkSize, "index": i, "bytes": encode([]byte(after[i*chunkSize : min(len(after), (i+1)*chunkSize)]))})
		}
		if got := receive(t, c, "saveresult"); got["state"] != "committed" {
			t.Fatal(got)
		}
	}
	a := distinct("cli", limit-4096)
	cli(a, 71)
	b := distinct("browser", limit-2048)
	save(a, b, 72)
	full := b[:len(b)-4] + strings.Repeat("n", 2048) + "</p>"
	save(b, full, 73)
	edited := strings.Replace(full, "nnnn", "EDIT", 1)
	cli(edited, 74)
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	if len(edited) != limit || v.Content["html"] != edited {
		t.Fatal("wrong source after exact-cap CLI follow-up")
	}
}

func TestBlockImageAndDescriptorCommitTogether(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	f.manage(t, "page.create", object{"pageId": id(1), "title": "Files", "pageType": "blocks", "source": ""})
	ctx := t.Context()
	raw, err := os.ReadFile("../../../../../extensions/tmt-page/contracts/vectors/block-attachments-v1.json")
	must(t, err)
	var vector struct {
		Descriptor pagemodel.AttachmentDescriptor
	}
	must(t, json.Unmarshal(raw, &vector))
	d := vector.Descriptor
	d.Space, d.Page, d.AuthorDevice, d.AttachmentID = f.Space(), id(1), f.local.ID, id(80)
	d.Signature = encode(bytes.Repeat([]byte{1}, 64))
	d.Source.SourceDigest = fmt.Sprintf("%x", sha256.Sum256(nil))
	c := f.dial(t, 4, "colab-commit-position-v1")
	send := func(n int) object {
		t.Helper()
		image := object{"src": "colab-attachment:" + d.AttachmentID}
		insert := object{"op": "insert", "id": id(70), "type": "image", "props": object{"images": []any{image}}}
		f.send(t, c, "blocks", object{"operationId": id(n), "ops": []any{insert}, "attachments": pagemodel.DocumentAttachmentChange{Set: []pagemodel.AttachmentDescriptor{d}}})
		return receive(t, c, "blocksresult")
	}
	if got := send(81); got["code"] != "COLAB_INVALID" {
		t.Fatal(got)
	}
	func() {
		f.writer.Lock()
		defer f.writer.Unlock()
		base, err := f.owner.Read(ctx, id(1))
		must(t, err)
		if len(base.Content["blocks"].(object)) != 0 || base.Content["meta"].(object)["attachments"] != nil {
			t.Fatal("partial edit")
		}
		h, err := d.Hash()
		must(t, err)
		proof := pagemodel.AttachmentPublication{Version: 1, Kind: "attachment-publication", SpaceID: d.Space, PageID: d.Page, Epoch: d.Epoch, SenderDevice: d.AuthorDevice, MembershipRevision: d.MembershipRevision, AttachmentID: d.AttachmentID, DescriptorHash: fmt.Sprintf("%x", h), Source: d.Source, BaseRevision: base.Revision}
		var value object
		must(t, json.Unmarshal(wire(t, proof), &value))
		seed, err := f.owner.PrepareOwn(ctx, base, f.local, id(82), []page.Record{{Root: "intents", Key: d.AttachmentID, Value: value}})
		must(t, err)
		_, _, err = f.owner.Commit(ctx, seed)
		must(t, err)
	}()
	if got := send(83); got["state"] != "committed" {
		t.Fatal(got)
	}
	f.writer.Lock()
	defer f.writer.Unlock()
	v, err := f.owner.Read(ctx, id(1))
	must(t, err)
	list, _ := v.Content["meta"].(object)["attachments"].([]any)
	if v.Content["blocks"].(object)[id(70)] == nil || len(list) != 1 || list[0].(object)["attachmentId"] != d.AttachmentID {
		t.Fatal("missing image or descriptor")
	}
}

// The images of a heavy page must not fold it again for each recheck: a fold
// holds the writer, and an answer needs it.
func TestImageRechecksReuseOneFoldUntilThePageOrDeviceChanges(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	f.manage(t, "page.create", object{"pageId": id(1), "title": "Files", "pageType": "blocks", "source": ""})
	ctx := t.Context()
	raw, err := os.ReadFile("../../../../../extensions/tmt-page/contracts/vectors/block-attachments-v1.json")
	must(t, err)
	var vector struct {
		Descriptor pagemodel.AttachmentDescriptor
	}
	must(t, json.Unmarshal(raw, &vector))
	d := vector.Descriptor
	d.Space, d.Page, d.AuthorDevice, d.AttachmentID = f.Space(), id(1), f.local.ID, id(80)
	d.Signature = encode(bytes.Repeat([]byte{1}, 64))
	d.Source.SourceDigest = fmt.Sprintf("%x", sha256.Sum256(nil))
	h, err := d.Hash()
	must(t, err)
	f.writer.Lock()
	base, err := f.owner.Read(ctx, id(1))
	f.writer.Unlock()
	must(t, err)
	cut, err := nativePage{f.Server}.Capture(ctx, id(1))
	must(t, err)
	must(t, nativePage{f.Server}.PublishProof(ctx, cut.Writer.Base, pagemodel.AttachmentPublication{Version: 1, Kind: "attachment-publication", SpaceID: d.Space, PageID: d.Page, Epoch: d.Epoch, SenderDevice: d.AuthorDevice, MembershipRevision: d.MembershipRevision, AttachmentID: d.AttachmentID, DescriptorHash: fmt.Sprintf("%x", h), Source: d.Source, BaseRevision: base.Revision}))
	c := f.dial(t, 4, "colab-commit-position-v1")
	f.send(t, c, "blocks", object{"operationId": id(83), "ops": []any{}, "attachments": pagemodel.DocumentAttachmentChange{Set: []pagemodel.AttachmentDescriptor{d}}})
	if got := receive(t, c, "blocksresult"); got["state"] != "committed" {
		t.Fatal(got)
	}
	p := &peer{server: f.Server}
	must(t, json.Unmarshal([]byte(device(t, 4).Get("Tmt-Device-Context")), &p.device))
	resolve := p.objectReference(scope{f.Space(), id(1), "1"})
	reference := func() pagemodel.AttachmentSelector {
		snap, err := f.owner.Store.Snapshot(ctx, f.owner.Key, id(1))
		must(t, err)
		return pagemodel.AttachmentSelector{Kind: "document-current", AttachmentID: d.AttachmentID, DescriptorHash: fmt.Sprintf("%x", h), ContentRevision: snap.Revision}
	}
	ref := reference()
	got, check, err := resolve(ctx, ref)
	must(t, err)
	if got != d {
		t.Fatal("wrong descriptor")
	}
	warm := p.objects.fold
	// A fold needs the writer, so holding it proves that none happens.
	f.writer.Lock()
	done := make(chan error, 1)
	go func() {
		for range 4 {
			if err := check(ctx); err != nil {
				done <- err
				return
			}
		}
		again, _, err := resolve(ctx, ref)
		if err == nil && again != d {
			err = errors.New("wrong reused descriptor")
		}
		done <- err
	}()
	select {
	case err = <-done:
		f.writer.Unlock()
		must(t, err)
	case <-time.After(requestWait):
		f.writer.Unlock()
		t.Fatal("an unchanged page was folded again")
	}

	insert := object{"op": "insert", "id": id(70), "type": "paragraph", "text": "Next"}
	f.send(t, c, "blocks", object{"operationId": id(84), "ops": []any{insert}})
	if got := receive(t, c, "blocksresult"); got["state"] != "committed" {
		t.Fatal(got)
	}
	if err = check(ctx); !errors.Is(err, objectchannel.ErrStale) {
		t.Fatal("a changed page kept the old reference", err)
	}
	if _, _, err = resolve(ctx, ref); !errors.Is(err, objectchannel.ErrStale) {
		t.Fatal("a changed page resolved the old reference", err)
	}
	ref = reference()
	_, check, err = resolve(ctx, ref)
	must(t, err)
	must(t, check(ctx))
	if p.objects.fold == warm || p.objects.fold.view.Revision != ref.ContentRevision {
		t.Fatal("a new revision did not replace the fold")
	}
	if _, _, err = p.objectReference(scope{f.Space(), id(1), "2"})(ctx, ref); !errors.Is(err, objectchannel.ErrDenied) {
		t.Fatal("another scope used the fold", err)
	}
	f.request(t, "POST", "/.tmt/remote/device-events", wire(t, object{"type": "device.revoked", "deviceId": id(4), "grantRevision": 2}), http.Header{"Tmt-Device-Event": {"1"}}, 200)
	if err = check(ctx); !errors.Is(err, objectchannel.ErrDenied) {
		t.Fatal("a revoked device kept reading", err)
	}
	if _, _, err = resolve(ctx, ref); !errors.Is(err, objectchannel.ErrDenied) {
		t.Fatal("a revoked device resolved a retained fold", err)
	}
}

func TestClosedPeerReleasesItsFold(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	c := f.dial(t, 4)
	f.hello(t, c, 4)
	f.hub.Lock()
	var p *peer
	for p = range f.peers {
	}
	f.hub.Unlock()
	// No attachment is named, but the page is folded to find that out.
	missing := pagemodel.AttachmentSelector{Kind: "message", WriterID: id(5), MessageID: id(79), MessageRevision: "1", AttachmentID: id(80), DescriptorHash: strings.Repeat("0", 64)}
	if _, _, err := p.objectReference(scope{f.Space(), id(1), "1"})(t.Context(), missing); err == nil {
		t.Fatal("resolved a missing attachment")
	}
	f.hub.Lock()
	warm := p.objects.fold != nil
	f.hub.Unlock()
	if !warm {
		t.Fatal("no fold to release")
	}
	c.CloseNow()
	settle(func() bool { f.hub.Lock(); defer f.hub.Unlock(); return !f.peers[p] }, func(gone bool) bool { return gone })
	f.hub.Lock()
	defer f.hub.Unlock()
	if f.peers[p] || p.objects.fold != nil {
		t.Fatal("a closed peer kept its fold")
	}
}

func TestDetachedHistoryKeepsLiveEpochAndChecksTheCurrentCut(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	ctx := t.Context()
	seed, err := f.owner.Store.Snapshot(ctx, f.owner.Key, id(1))
	must(t, err)
	f.manage(t, "page.share", object{"pageId": id(1), "mode": "link"})
	f.manage(t, "page.share", object{"pageId": id(1), "mode": "private"})
	sc := scope{f.Space(), id(1), "2"}
	p := &peer{server: f.Server, scope: sc, objects: mountedObjects{bound: sc}}
	must(t, json.Unmarshal([]byte(device(t, 4).Get("Tmt-Device-Context")), &p.device))
	req := wire(t, object{"method": "history", "historyId": id(31), "epoch": "1"})
	next := wire(t, object{"method": "historynext", "historyId": id(31)})
	got, err := p.historyRequest(ctx, sc, req)
	must(t, err)
	found := false
	for i := 0; ; i++ {
		var part object
		must(t, json.Unmarshal(got["frame"].(json.RawMessage), &part))
		if i > 8 || part["epoch"] != "1" || part["page"] != sc.Page || part["more"] != got["more"] || p.scope != sc {
			t.Fatal("history leaked across scopes", part)
		}
		if i == 0 && (len(part["membershipHead"].(object)["statements"].([]any)) != 0 || part["baseline"] != nil) {
			t.Fatal("replayed current bootstrap", part)
		}
		for _, entry := range part["streams"].([]any) {
			for _, tail := range entry.(object)["tail"].([]any) {
				if tail.(object)["envelope"] != encode(seed.Streams[f.local.ID].Updates[0].Bytes) {
					t.Fatal("wrong historical ciphertext")
				}
				found = true
			}
		}
		if got["more"] == false {
			break
		}
		got, err = p.historyRequest(ctx, sc, next)
		must(t, err)
	}
	if !found || p.objects.history != nil {
		t.Fatal("incomplete historical read")
	}
	_, err = p.historyRequest(ctx, sc, req)
	must(t, err)
	if _, err = p.historyRequest(ctx, sc, wire(t, object{"method": "historycancel", "historyId": id(31)})); err != nil || p.objects.history != nil {
		t.Fatal("cancel retained frames", err)
	}
	if _, err = p.historyRequest(ctx, sc, next); !errors.Is(err, objectchannel.ErrInvalid) {
		t.Fatal("resumed cancelled transfer", err)
	}
	_, err = p.historyRequest(ctx, sc, req)
	must(t, err)
	f.manage(t, "page.archive", object{"pageId": id(1)})
	if _, err = p.historyRequest(ctx, sc, next); !errors.Is(err, objectchannel.ErrStale) || p.objects.history != nil {
		t.Fatal("old cut survived a management change", err)
	}
	f.manage(t, "page.unarchive", object{"pageId": id(1)})
	f.manage(t, "page.history", object{"pageId": id(1), "mode": "current"})
	if _, err = p.historyRequest(ctx, sc, req); !errors.Is(err, objectchannel.ErrDenied) {
		t.Fatal("current-only history yielded earlier frames", err)
	}
	p.reader = id(25)
	if _, err = p.historyRequest(ctx, sc, req); !errors.Is(err, objectchannel.ErrDenied) {
		t.Fatal("reader received owner history", err)
	}
}

func TestHistoricalMessageReadChecksSelectorAndCurrentOwner(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 4)
	f.register(t, 5)
	ctx := t.Context()
	v, err := f.owner.Read(ctx, id(1))
	must(t, err)
	raw, err := os.ReadFile("../../../../../extensions/tmt-page/contracts/vectors/block-attachments-v1.json")
	must(t, err)
	var vector struct {
		Descriptor pagemodel.AttachmentDescriptor
	}
	must(t, json.Unmarshal(raw, &vector))
	d := vector.Descriptor
	w := page.Writer{ID: id(5), Seed: [32]byte{5}}
	d.Space, d.Page, d.AuthorDevice, d.AttachmentID = f.Space(), id(1), w.ID, id(80)
	d.Epoch, d.Namespace, d.MembershipRevision = "1", "own", "2"
	d.Source = pagemodel.AttachmentSource{Kind: "message", WriterID: w.ID, MessageID: id(79), Revision: "1"}
	d.Signature = encode(bytes.Repeat([]byte{1}, 64))
	h, err := d.Hash()
	must(t, err)
	msg := object{"version": 1, "kind": "comment", "spaceId": d.Space, "pageId": d.Page, "epoch": d.Epoch, "senderDevice": w.ID, "revision": "1", "deleted": false, "deviceName": "Laptop", "at": "2", "messageId": id(79), "thread": object{"writer": w.ID, "id": w.ID}, "body": "Routed attachment", "attachments": []any{d}}
	var value object
	must(t, json.Unmarshal(wire(t, msg), &value))
	pub, err := f.owner.PrepareOwn(ctx, v, w, id(81), []page.Record{{Root: "messages", Key: id(79) + ":1", Value: value}})
	must(t, err)
	_, _, err = f.owner.Commit(ctx, pub)
	must(t, err)
	f.manage(t, "page.share", object{"pageId": id(1), "mode": "link"})
	f.manage(t, "page.share", object{"pageId": id(1), "mode": "private"})
	p := &peer{server: f.Server}
	must(t, json.Unmarshal([]byte(device(t, 4).Get("Tmt-Device-Context")), &p.device))
	ref := pagemodel.AttachmentSelector{Kind: "message", WriterID: w.ID, MessageID: id(79), MessageRevision: "1", AttachmentID: d.AttachmentID, DescriptorHash: fmt.Sprintf("%x", h)}
	check := func(epoch string) objectchannel.Check {
		t.Helper()
		resolve := p.objectReference(scope{f.Space(), id(1), epoch})
		got, current, err := resolve(ctx, ref)
		must(t, err)
		if got != d {
			t.Fatal("wrong retained descriptor")
		}
		bad := ref
		bad.DescriptorHash = strings.Repeat("0", 64)
		if _, _, err = resolve(ctx, bad); err == nil {
			t.Fatal("changed descriptor hash accepted")
		}
		return current
	}
	old := check("2")
	f.request(t, "POST", "/.tmt/remote/device-events", wire(t, object{"type": "device.revoked", "deviceId": w.ID, "grantRevision": 2}), http.Header{"Tmt-Device-Event": {"1"}}, 200)
	if _, err := f.owner.FreshKey(t.Context(), id(1)); err != nil {
		t.Fatal(err)
	}
	if old(ctx) == nil {
		t.Fatal("stale authority survived rotation")
	}
	must(t, check("3")(ctx))
}

func TestDesignScaleCatalogMatchesVerifiedPageRevisions(t *testing.T) {
	f := start(t)
	ctx := t.Context()
	for i := range 125 {
		must(t, f.owner.Create(ctx, id(1000+i), f.local, object{"meta": object{"title": fmt.Sprintf("Page %d", i)}, "html": "<h1>Document</h1>"}))
	}
	f.register(t, 4)
	var deviceContext spacestore.DeviceContext
	must(t, json.Unmarshal([]byte(device(t, 4).Get("Tmt-Device-Context")), &deviceContext))
	boot, err := f.owner.Store.BootstrapOwner(ctx, f.owner.Key, deviceContext, id(1000), 1, 0)
	must(t, err)
	if len(boot.Statements) != 126 || len(boot.Wraps) == 0 {
		t.Fatal("incomplete owner bootstrap")
	}
	f.managePage(t, id(1050), "page.share", object{"pageId": id(1050), "mode": "link"})
	c, err := f.Catalog(ctx)
	must(t, err)
	if len(c.Pages) != 125 || c.Revision != "127" {
		t.Fatal(len(c.Pages), c.Revision)
	}
	for _, row := range c.Pages {
		snap, err := f.owner.Store.Snapshot(ctx, f.owner.Key, row.ID)
		must(t, err)
		sharing := "private"
		if row.ID == id(1050) {
			sharing = "link"
		}
		if row.Revision != snap.Revision || row.Sharing != sharing {
			t.Fatal(row.ID, row.Revision, snap.Revision)
		}
	}
}

func TestSavedHTMLTreeListsTitlesAndOrderedChildrenDuringAnotherWrite(t *testing.T) {
	f := start(t)
	ctx := t.Context()
	for i, title := range []string{"Library", "Components", "Button", "Badge"} {
		meta := object{"title": title}
		switch i {
		case 0:
			meta["work"] = object{"version": json.Number("2"), "order": []any{id(2)}}
		case 1:
			meta["work"] = object{"version": json.Number("2"), "order": []any{id(4), id(3)}}
		case 2:
			meta["pageState"] = "done"
		}
		must(t, f.owner.Create(ctx, id(i+1), f.local, object{"meta": meta, "html": "before"}))
	}
	f.register(t, 5)
	for i := 1; i <= 4; i++ {
		c := f.dial(t, 5)
		source := fmt.Sprintf("<p>Page %d</p>", i)
		must(t, c.Write(ctx, websocket.MessageText, wire(t, object{"version": 1, "space": f.Space(), "epoch": "1", "page": id(i), "type": "save", "operationId": id(20 + i), "baseSha256": digest([]byte("before")), "sourceSha256": digest([]byte(source)), "source": encode([]byte(source))})))
		if got := receive(t, c, "saveresult"); got["state"] != "committed" {
			t.Fatal(got)
		}
	}
	f.writer.Lock()
	defer f.writer.Unlock()
	c, err := f.listed(ctx, "")
	must(t, err)
	summaries := map[string]object{}
	for _, row := range c.Pages {
		if row.Title == "" || len(row.Summary) == 0 {
			t.Fatal("missing saved page display", row.ID)
		}
		var summary object
		must(t, json.Unmarshal(row.Summary, &summary))
		summaries[row.Title] = summary
	}
	assert := func(title, key string, want object) {
		t.Helper()
		if !bytes.Equal(wire(t, summaries[title][key]), wire(t, want)) {
			t.Fatal(title, key, summaries[title])
		}
	}
	assert("Library", "work", object{"done": 0, "total": 1, "stage": "in-progress"})
	assert("Components", "work", object{"done": 1, "total": 2, "stage": "in-progress"})
	assert("Components", "parent", object{"page": id(1), "index": 0})
	assert("Button", "parent", object{"page": id(2), "index": 1})
	assert("Badge", "parent", object{"page": id(2), "index": 0})
}

func TestStorageReclaimCombinesOnlyOnceAndPreservesSource(t *testing.T) {
	for _, path := range []string{local + "reclaim", "/api/storage/reclaim"} {
		t.Run(path, func(t *testing.T) {
			f := start(t)
			f.create(t)
			f.register(t, 2)
			var h http.Header
			if strings.HasPrefix(path, "/api/") {
				h = device(t, 2)
			}

			usage := func() *spacestore.Usage {
				u, err := f.owner.Store.Usage(t.Context(), f.owner.Key, id(1))
				must(t, err)
				return u
			}
			before := usage()
			check := func(dry bool, skipped any, freeable map[string]int64) {
				t.Helper()
				data := f.request(t, "POST", path, wire(t, object{"version": 1, "page": id(1), "dryRun": dry}), h, 200)
				after := usage()
				saved := max(before.Content+before.History-after.Content-after.History, 0)
				expected := wire(t, object{"version": 1, "page": id(1), "dryRun": dry, "skipped": skipped, "kept": []string{"comments", "threads", "archive"}, "freeable": freeable, "freed": object{"files": 0, "history": saved}})
				if !bytes.Equal(data, expected) {
					t.Fatalf("got %s, want %s", data, expected)
				}
				before = after
			}
			check(false, "shared-history", before.Freeable)
			f.manage(t, "page.history", object{"pageId": id(1), "mode": "current"})
			conn := f.dial(t, 2)
			f.hello(t, conn, 2)
			before = usage()
			f.request(t, "POST", path, wire(t, object{"version": 1, "page": id(1), "dryRun": nil}), h, 400)
			check(true, nil, before.Freeable)
			if before.Skipped != nil {
				t.Fatal("preview changed the tail")
			}
			check(false, nil, before.Freeable)
			if before.Skipped == nil || *before.Skipped != "no-tail" {
				t.Fatal("tail remains")
			}
			snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, id(1))
			must(t, err)
			for _, ns := range []spacestore.Namespace{spacestore.Content, spacestore.Own} {
				cp := snap.Streams[f.local.ID].Checkpoints[ns]
				got := receive(t, conn, "checkpoint")
				if cp.Sequence == 0 || got["envelopeHash"] != encode(cp.Hash[:]) {
					t.Fatal("incorrect cut", got)
				}
			}
			check(false, "no-tail", before.Freeable)
			v, err := f.owner.Read(t.Context(), id(1))
			must(t, err)
			if v.Content["html"] != "first" {
				t.Fatal("reclaim changed source")
			}
		})
	}
}

func TestReclaimThroughTheServeRefusesAPageWithNoOldContent(t *testing.T) {
	f := start(t)
	f.create(t)
	before, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	if _, err := Reclaim(t.Context(), f.root, f.exe, id(1)); !errors.Is(err, page.ErrNoHistory) {
		t.Fatal("discarded a page with no old content", err)
	}
	after, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	if after.Revision != before.Revision {
		t.Fatal("a refused discard moved the page")
	}
}

func TestStorageReclaimReportsFailureWithoutDiscardingTail(t *testing.T) {
	f := start(t)
	f.create(t)
	f.register(t, 2)
	f.manage(t, "page.history", object{"pageId": id(1), "mode": "current"})
	// A writer without its signing key cannot commit either checkpoint.
	f.writer.Lock()
	f.local.Seed = [32]byte{}
	f.writer.Unlock()
	data := f.request(t, "POST", "/api/storage/reclaim", wire(t, object{"version": 1, "page": id(1)}), device(t, 2), 503)
	var report object
	must(t, json.Unmarshal(data, &report))
	if len(report) != 8 || report["dryRun"] != false || report["page"] != id(1) || report["error"].(object)["code"] != "COLAB_UNAVAILABLE" || report["freed"].(object)["history"] != float64(0) {
		t.Fatal(report)
	}
	snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, id(1))
	must(t, err)
	st := snap.Streams[f.local.ID]
	if len(st.Checkpoints) != 0 || len(st.Updates) == 0 {
		t.Fatal("failed combine discarded tail")
	}
}

// #2170: a quiet tab answers the server's Pings and keeps its socket; a peer
// that answers nothing is closed once it has been idle that long.
func TestIdleSocketStaysWhileItAnswersPingsAndClosesWhenSilent(t *testing.T) {
	keepalive, idle := syncKeepalive, syncIdle
	syncKeepalive, syncIdle = 20*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { syncKeepalive, syncIdle = keepalive, idle })
	f := start(t)
	f.create(t)
	f.register(t, 4)
	peers := func() int {
		f.hub.Lock()
		defer f.hub.Unlock()
		return len(f.peers)
	}
	until := func(want int) {
		t.Helper()
		deadline := time.Now().Add(20 * syncIdle)
		for peers() != want {
			if time.Now().After(deadline) {
				t.Fatalf("%d peers, want %d", peers(), want)
			}
			time.Sleep(syncKeepalive)
		}
	}
	live := f.dial(t, 4)
	closed := make(chan error, 1)
	go func() {
		_, _, err := live.Read(context.Background())
		closed <- err
	}()
	select {
	case err := <-closed:
		t.Fatal("a quiet tab that answers Pings was closed:", err)
	case <-time.After(5 * syncIdle):
	}
	f.dial(t, 4) // Never reads, so it never answers a Ping.
	until(2)
	until(1)
	select {
	case err := <-closed:
		t.Fatal("the answering tab was closed:", err)
	default:
	}
}
