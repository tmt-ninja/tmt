package serve

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"github.com/tmt-ninja/tmt/go/test/colabpages"
)

const guestMember, guestPhone = 70, 71

func memberContext(member, n int) colabstore.DeviceContext {
	key := colabmodel.SigningPublicKey([32]byte{byte(n)})
	return colabstore.DeviceContext{ID: id(n), Kind: "browser", Origin: "https://hub.example", Name: "Phone", PublicKey: encode(key[:]), Revision: 1, MemberID: id(member), MemberRole: "user", MemberKind: "person"}
}

func contextHeader(t testing.TB, c colabstore.DeviceContext) http.Header {
	return http.Header{"Tmt-Device-Context": {string(wire(t, c))}}
}

// hubFixture is a hub whose first page has a guest, who has not come yet.
func hubFixture(t *testing.T) *fixture {
	t.Helper()
	f := typedFixture(t)
	must(t, f.allowGuests(t.Context()))
	f.invite(t, guestMember)
	return f
}

func (f *fixture) invite(t *testing.T, member int) {
	t.Helper()
	now := uint64(time.Now().UnixMilli())
	must(t, f.owner.Pages.Local.InviteGuest(t.Context(), pagestore.Guest{Member: id(member), Page: id(1), Name: "Sam", Invite: "i", Expires: now + 60_000, Invited: now}))
}

type guestTab struct {
	t        *testing.T
	c        *websocket.Conn
	writer   string
	number   uint64
	revision uint64
	pending  map[string][]json.RawMessage
	heard    func([]byte) // each message, before a test looks for one
}

func (f *fixture) dialGuest(t *testing.T, d colabstore.DeviceContext) (*websocket.Conn, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), receiveWait)
	defer cancel()
	c, resp, err := websocket.Dial(ctx, "ws://colab"+guestPath, &websocket.DialOptions{HTTPClient: f.client, HTTPHeader: contextHeader(t, d), Subprotocols: []string{guestProtocol}})
	if err != nil {
		if resp == nil {
			t.Fatal(err)
		}
		return nil, resp.StatusCode
	}
	c.SetReadLimit(1 << 20)
	t.Cleanup(func() { c.CloseNow() })
	return c, 101
}

func (f *fixture) guestTab(t *testing.T) *guestTab {
	t.Helper()
	c, code := f.dialGuest(t, memberContext(guestMember, guestPhone))
	if code != 101 {
		t.Fatal(code)
	}
	return &guestTab{t: t, c: c, pending: map[string][]json.RawMessage{}}
}

func (g *guestTab) put(fields object) {
	g.t.Helper()
	must(g.t, g.c.Write(g.t.Context(), websocket.MessageText, wire(g.t, fields)))
}

func (g *guestTab) read() (string, json.RawMessage, error) {
	var raw []byte
	for {
		ctx, cancel := context.WithTimeout(g.t.Context(), receiveWait)
		_, message, err := g.c.Read(ctx)
		cancel()
		if err != nil {
			return "", nil, err
		}
		var f struct {
			Type, Bytes  string
			Index, Count int
		}
		must(g.t, json.Unmarshal(message, &f))
		part, _ := colabmodel.Binary(f.Bytes, chunkSize)
		raw = append(raw, part...)
		if f.Index+1 == f.Count {
			if g.heard != nil {
				g.heard(append([]byte(f.Type+" "), raw...))
			}
			return f.Type, raw, nil
		}
	}
}

// next reads the next message of a kind and keeps the others.
func (g *guestTab) next(kind string, into any) {
	g.t.Helper()
	for len(g.pending[kind]) == 0 {
		got, raw, err := g.read()
		must(g.t, err)
		g.pending[got] = append(g.pending[got], raw)
	}
	raw := g.pending[kind][0]
	g.pending[kind] = g.pending[kind][1:]
	must(g.t, json.Unmarshal(raw, into))
}

func (g *guestTab) join() pageJoined {
	g.t.Helper()
	g.put(object{"type": "page-join", "writer": id(81), "fresh": true})
	var j pageJoined
	g.next("page-joined", &j)
	g.writer, g.revision, g.number = id(81), j.Revision, j.Last
	return j
}

func (g *guestTab) send(ops ...colabschema.PageOp) {
	g.t.Helper()
	g.put(object{"type": "page-change", "change": colabschema.PageChange{Number: g.number + 1, Base: g.revision, Ops: ops}})
}

func (g *guestTab) changed() colabschema.AppliedChange {
	g.t.Helper()
	var c colabschema.AppliedChange
	g.next("page-changed", &c)
	g.revision = c.Revision
	if c.Writer == g.writer {
		g.number = c.Number
	}
	return c
}

func (g *guestTab) comment(operation int, c page.GuestComment) object {
	g.t.Helper()
	g.put(object{"type": "comment", "operation": id(operation), "comment": c})
	var answer object
	g.next("commented", &answer)
	return answer
}

func typed(text string) colabschema.PageOp {
	return colabschema.PageOp{ID: id(typedBlock), Text: colabschema.Delta{{Insert: text}}}
}

func insert(op object) colabschema.PageOp {
	op["op"] = "insert"
	return colabschema.PageOp{Edit: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{op}}}}
}

func insertFile(file string) colabschema.PageOp {
	return insert(object{"id": id(31), "type": "image", "props": fileProps(file)})
}

func (g *guestTab) closed() time.Duration {
	g.t.Helper()
	began := time.Now()
	for {
		if _, _, err := g.read(); err != nil {
			return time.Since(began)
		}
	}
}

func TestAGuestAndTheOwnerEditOnePage(t *testing.T) {
	f := hubFixture(t)
	owner := f.openTab(t, f.dial(t, 4, pageStoreProtocol), id(4))
	owner.next("page-ready")
	owner.join(id(80), true)
	g := f.guestTab(t)
	if j := g.join(); j.Earlier || j.Page == nil || j.Page.Blocks[id(typedBlock)] == nil {
		t.Fatalf("%+v", j)
	}
	g.send(typed("Hi. "))
	g.changed()
	owner.changed()
	owner.send(typed("Yes. "))
	owner.changed()
	if c := g.changed(); c.Writer != id(80) {
		t.Fatalf("%+v", c)
	}
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	if raw := string(wire(t, v.Content)); !strings.Contains(raw, "Yes. Hi. Start.") {
		t.Fatal(raw)
	}
	g.send(insert(object{"id": id(30), "type": "mockup", "props": object{"markup": "<p>x</p>"}}))
	var refused object
	if g.next("page-refused", &refused); refused["code"] != "COLAB_GUEST" {
		t.Fatal(refused)
	}
}

// Only a share service says why.
func TestAGuestWhoFindsNoRoomHearsNothing(t *testing.T) {
	f := hubFixture(t)
	noRoomToJoin(t, f.root)
	g := f.guestTab(t)
	g.put(object{"type": "page-join", "writer": id(81), "fresh": true})
	if kind, raw, err := g.read(); err == nil {
		t.Fatal(kind, string(raw))
	}
}

func TestAGuestsCommentReachesThePage(t *testing.T) {
	f := hubFixture(t)
	g := f.guestTab(t)
	g.join()
	var told struct {
		Writer  string
		Threads []page.Thread
	}
	g.next("threads", &told)
	if len(told.Threads) != 0 {
		t.Fatalf("%+v", told)
	}
	c := page.GuestComment{Block: id(typedBlock), Body: "Is this right?"}
	for range 2 { // the answer was lost
		if answer := g.comment(90, c); answer["code"] != nil || answer["operation"] != id(90) {
			t.Fatal(answer)
		}
	}
	g.next("threads", &told)
	if len(told.Threads) != 1 || told.Threads[0].Writer != told.Writer || len(told.Threads[0].Comments) != 1 {
		t.Fatalf("%+v", told)
	}
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	if all := v.Conversations().Threads; len(all) != 1 || !all[0].Guest || !all[0].Comments[0].Guest || all[0].Comments[0].DeviceName != "Sam" {
		t.Fatalf("%+v", all)
	}
	if answer := g.comment(91, page.GuestComment{Block: id(99), Body: "x"}); answer["code"] != "COLAB_INVALID" {
		t.Fatal(answer)
	}
}

// Whoever takes the block off the page, the guest, the owner's browser or a
// command, the guest gets the comments of what is shown then.
func TestAGuestOfALocalPageGetsTheCommentsOfWhatItShows(t *testing.T) {
	f := hubFixture(t)
	owner := f.openTab(t, f.dial(t, 4, pageStoreProtocol), id(4))
	owner.next("page-ready")
	owner.join(id(80), true)
	g := f.guestTab(t)
	g.join()
	told := func(want int) {
		t.Helper()
		var got struct{ Threads []page.Thread }
		for g.next("threads", &got); len(got.Threads) != want; g.next("threads", &got) {
		}
	}
	if answer := g.comment(90, page.GuestComment{Block: id(typedBlock), Body: "Is this right?"}); answer["code"] != nil {
		t.Fatal(answer)
	}
	told(1)
	op := func(kind string) object { return object{"op": kind, "id": id(typedBlock)} }
	change := func(kind string) colabschema.PageOp {
		return colabschema.PageOp{Edit: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{op(kind)}}}}
	}
	for i, by := range []func(kind string){
		func(kind string) { g.send(change(kind)); g.changed(); owner.changed() },
		func(kind string) { owner.send(change(kind)); g.changed(); owner.changed() },
		func(kind string) { f.command(t, op(kind)); g.changed(); owner.changed() },
	} {
		by("delete")
		told(0)
		g.join()
		var got struct{ Threads []page.Thread }
		if g.next("threads", &got); len(got.Threads) != 0 {
			t.Fatalf("%d, on the way back: %+v", i, got.Threads)
		}
		v, err := f.owner.Read(t.Context(), id(1))
		must(t, err)
		if n := len(v.Conversations().Threads); n != 1 {
			t.Fatal("the owner gets every comment, not", n)
		}
		by("restore")
		told(1)
	}
}

func TestAGuestAsksForNothingElse(t *testing.T) {
	f := hubFixture(t)
	f.otherPage(t, 9)
	f.guestTab(t).join()
	h := contextHeader(t, memberContext(guestMember, guestPhone))
	want := string(f.request(t, "POST", guestPath, nil, h, 403))
	for _, path := range []string{"/api/pages", "/api/pages/" + id(1), "/api/pages/" + id(9), "/api/pages/" + id(98), "/api/templates", "/api/serve-release", "/api/devices/register", "/api/events", "/sync", "/api/guest/x", ManagementPath, AttachReadPath, BrowserManagementPath} {
		for _, method := range []string{"GET", "POST"} {
			if got := string(f.request(t, method, path, nil, h, 403)); got != want {
				t.Errorf("%s %s: %s", method, path, got)
			}
		}
	}
	for name, frame := range map[string]object{
		"another page":    {"type": "page-join", "writer": id(82), "fresh": true, "page": id(9)},
		"earlier texts":   {"type": "page-earlier", "number": "1", "block": ""},
		"an owner's kind": {"type": "hello", "device": id(guestPhone)},
		"a question":      {"type": "comment", "operation": id(92), "comment": object{"block": id(typedBlock), "body": "x", "questionId": id(typedBlock)}},
		"a file":          {"type": "comment", "operation": id(93), "comment": object{"block": id(typedBlock), "body": "x", "attachments": []any{}}},
	} {
		g := f.guestTab(t)
		g.join()
		g.put(frame)
		g.closed()
		if v, err := f.owner.Read(t.Context(), id(1)); err != nil || len(v.Conversations().Threads) != 0 {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOnlyTheInvitedPersonComesIn(t *testing.T) {
	f := hubFixture(t)
	f.guestTab(t)
	stranger := memberContext(72, 73)
	otherKey := memberContext(guestMember, guestPhone)
	key := colabmodel.SigningPublicKey([32]byte{99})
	otherKey.PublicKey = encode(key[:])
	agent := memberContext(guestMember, guestPhone)
	agent.MemberKind, agent.Kind = "agent", "cli"
	networkOwner := memberContext(guestMember, guestPhone)
	networkOwner.Owner, networkOwner.MemberRole = true, "owner"
	local := memberContext(guestMember, guestPhone)
	local.Origin = "http://localhost"
	for name, d := range map[string]colabstore.DeviceContext{"a stranger": stranger, "another key": otherKey, "an agent": agent, "a network owner": networkOwner, "a local origin": local} {
		if _, code := f.dialGuest(t, d); code != 403 {
			t.Errorf("%s: %d", name, code)
		}
	}
	plain := typedFixture(t) // not a hub
	if _, code := plain.dialGuest(t, memberContext(guestMember, guestPhone)); code != 403 {
		t.Error("a space without guests let one in")
	}
}

func TestAGuestIsToldWhetherTheyStillHaveAccess(t *testing.T) {
	f := hubFixture(t)
	ask := func(f *fixture, d colabstore.DeviceContext) int {
		r := httptest.NewRequest("GET", guestPath, nil)
		r.Header = contextHeader(t, d)
		w := httptest.NewRecorder()
		f.ServeHTTP(w, r)
		if w.Body.Len() != 0 && w.Code == 204 {
			t.Error(w.Body)
		}
		return w.Code
	}
	d := memberContext(guestMember, guestPhone)
	if code := ask(f, d); code != 204 {
		t.Fatal(code)
	}
	if code := ask(f, memberContext(72, 73)); code != 403 {
		t.Error("a stranger:", code)
	}
	must(t, f.removeGuest(t.Context(), id(1), id(guestMember)))
	if code := ask(f, d); code != 403 {
		t.Error("after the removal:", code)
	}
	if code := ask(typedFixture(t), d); code != 403 {
		t.Error("a space without guests:", code)
	}
}

func TestTheAppOpensAsTheGuestsViewForAGuestOnly(t *testing.T) {
	app, err := ReadApp(fstest.MapFS{
		"index.html":    {Data: []byte(`<head></head><script src="./assets/app.js"></script>`)},
		"renderer.html": {Data: []byte("opaque")}, "mockup-renderer.html": {Data: []byte("opaque")}, "reader.html": {Data: []byte("<head></head>")},
		"assets/app.js": {Data: []byte("app")}, "assets/app.css": {Data: []byte("body{}")},
	})
	must(t, err)
	get := func(f *fixture, path, context string) *httptest.ResponseRecorder {
		f.app = app
		r := httptest.NewRequest("GET", path, nil)
		if context != "" {
			r.Header.Set("Tmt-Device-Context", context)
		}
		w := httptest.NewRecorder()
		f.ServeHTTP(w, r)
		return w
	}
	const mark = `name="tmt-colab-guest"`
	guest := string(wire(t, memberContext(guestMember, guestPhone)))
	owner := `{"owner":true,"deviceId":"d","name":"n"}`
	hub := hubFixture(t)
	if w := get(hub, "/", guest); w.Code != 200 || !strings.Contains(w.Body.String(), mark) {
		t.Errorf("a guest: %d %s", w.Code, w.Body)
	}
	if w := get(hub, "/assets/"+app.version+"/app.js", guest); w.Code != 200 {
		t.Error("a guest's script:", w.Code)
	}
	for name, w := range map[string]*httptest.ResponseRecorder{"the owner": get(hub, "/", owner), "nobody": get(hub, "/", "")} {
		if w.Code != 200 || strings.Contains(w.Body.String(), mark) {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := get(typedFixture(t), "/", guest); w.Code != 400 {
		t.Error("a space without guests:", w.Code)
	}
}

func TestRemovalEndsEverythingAtOnce(t *testing.T) {
	f := hubFixture(t)
	g, second := f.guestTab(t), f.guestTab(t)
	g.join()
	g.send(typed("Hi. "))
	g.changed()
	must(t, f.removeGuest(t.Context(), id(1), id(guestMember)))
	for _, tab := range []*guestTab{g, second} {
		if took := tab.closed(); took > time.Second {
			t.Errorf("a tab stayed open for %s", took)
		}
	}
	if _, code := f.dialGuest(t, memberContext(guestMember, guestPhone)); code != 403 {
		t.Fatal(code)
	}
	d := memberContext(guestMember, guestPhone)
	grant := pagestore.Guest{Member: id(guestMember), Page: id(1), Name: "Sam"}
	if err := f.guestComment(t.Context(), f.guestVisitor(d, grant), grant.Name, id(95), page.GuestComment{Block: id(typedBlock), Body: "late"}); err != colabstore.ErrDenied {
		t.Fatal(err) // one that was on its way
	}
	f.invite(t, 74)
	if _, code := f.dialGuest(t, d); code != 403 {
		t.Fatal("an old member came in with a new grant")
	}
	if _, code := f.dialGuest(t, memberContext(74, 75)); code != 101 {
		t.Fatal(code)
	}
}

// again is the hub after a restart.
func (f *fixture) again(t *testing.T) *fixture {
	t.Helper()
	f.Stop()
	must(t, <-f.done)
	next := serveAt(t, f.root, f.exe, "")
	must(t, next.allowGuests(t.Context()))
	return next
}

func TestAGrantAndItsEndLastThroughARestart(t *testing.T) {
	f := hubFixture(t)
	d := memberContext(guestMember, guestPhone)
	f.guestTab(t).join()
	f = f.again(t)
	g := f.guestTab(t)
	g.put(object{"type": "page-join", "writer": id(81), "fresh": false})
	var j pageJoined
	if g.next("page-joined", &j); j.Page == nil {
		t.Fatalf("%+v", j)
	}
	must(t, f.removeGuest(t.Context(), id(1), id(guestMember)))
	f = f.again(t)
	if _, code := f.dialGuest(t, d); code != 403 {
		t.Fatal(code)
	}
}

// waitsToSend reports that what a guest's tab gets from this method waits for the tab.
func waitsToSend(method string) bool {
	stacks := make([]byte, 1<<20)
	stacks = stacks[:runtime.Stack(stacks, true)]
	return slices.ContainsFunc(strings.Split(string(stacks), "\n\n"), func(one string) bool {
		return strings.Contains(one, "(*guestPeer)."+method+"(") && strings.Contains(one, "(*guestPeer).send(") && strings.Contains(one, "sync.(*Mutex).Lock")
	})
}

// The hub closes the owner's files only after nothing of a guest reads from them (#8901).
func TestStoppingWaitsForAGuestsCommentUpdate(t *testing.T) {
	f := hubFixture(t)
	g := f.guestTab(t)
	g.join()
	g.next("threads", &object{}) // the first update has been told
	f.hub.Lock()
	var tab *guestPeer
	for g := range f.guests {
		tab = g
	}
	f.hub.Unlock()
	// The tab takes nothing now, so the update that is due stays under way.
	tab.sending.Lock()
	f.hub.Lock()
	f.guestThreadsDue(id(1))
	f.hub.Unlock()
	// An update that has not got so far ends by itself when the hub stops.
	deadline := time.Now().Add(receiveWait)
	for !waitsToSend("tellThreads") {
		if time.Now().After(deadline) {
			tab.sending.Unlock()
			t.Fatal("the update did not get to the tab")
		}
		time.Sleep(time.Millisecond)
	}
	f.Stop()
	<-tab.ctx.Done()
	select {
	case err := <-f.done:
		tab.sending.Unlock()
		t.Fatal("the hub stopped before the guest's update ended", err)
	case <-time.After(500 * time.Millisecond):
	}
	tab.sending.Unlock()
	must(t, <-f.done)
}

func TestARestoredHubIsClosedToGuests(t *testing.T) {
	f := hubFixture(t)
	f.guestTab(t).join()
	to := filepath.Join(t.TempDir(), "saved")
	report, err := backupOf(t, f.root, to)
	must(t, err)
	empty, err := os.MkdirTemp("", "cs-")
	must(t, err)
	t.Cleanup(func() { must(t, colabpages.RemoveAll(empty)) })
	key, err := os.ReadFile(report.KeyFile)
	must(t, err)
	must(t, os.Rename(filepath.Join(to, "colab"), filepath.Join(empty, "colab")))
	must(t, os.Mkdir(empty+".keys", 0o700))
	must(t, os.WriteFile(filepath.Join(empty+".keys", filepath.Base(report.KeyFile)), key, 0o600))
	restored := serveAt(t, empty, f.exe, "")
	must(t, restored.allowGuests(t.Context()))
	if _, code := restored.dialGuest(t, memberContext(guestMember, guestPhone)); code != 403 {
		t.Fatal(code)
	}
	if list, err := restored.owner.Pages.Local.Guests(t.Context()); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	f.guestTab(t) // the one that was copied goes on
}
