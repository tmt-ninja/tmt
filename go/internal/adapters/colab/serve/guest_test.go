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
	must(t, f.owner.Pages.Guests().InviteGuest(t.Context(), pagestore.Guest{Member: id(member), Page: id(1), Name: "Sam", Invite: "i", Expires: now + 60_000, Invited: now}))
}

type guestTab struct {
	t        *testing.T
	c        *websocket.Conn
	number   uint64
	revision uint64
	pending  map[string][]json.RawMessage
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
	g.revision, g.number = j.Revision, j.Last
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
	if c.Writer == id(81) {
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

func TestAGuestSeesTheCommentsOfTheCurrentBlocks(t *testing.T) {
	f := hubFixture(t)
	owner := f.openTab(t, f.dial(t, 4, pageStoreProtocol), id(4))
	owner.next("page-ready")
	owner.join(id(80), true)
	g := f.guestTab(t)
	g.join()
	type comments struct {
		Writer  string
		Threads []struct {
			Writer, Id string
			Anchor     page.BlockAnchor
			Comments   []page.Comment
		}
	}
	// Each one is read into a new value: decoding over the last keeps its quote.
	next := func(g *guestTab) (told comments) {
		t.Helper()
		g.next("threads", &told)
		return told
	}
	next(g)
	if answer := g.comment(90, page.GuestComment{Block: id(typedBlock), Quote: &page.Quote{Exact: "Start."}, Body: "Look"}); answer["code"] != nil {
		t.Fatal(answer)
	}
	told := next(g)
	if len(told.Threads) != 1 || told.Threads[0].Anchor.Quote == nil {
		t.Fatalf("%+v", told)
	}
	thread := page.Reference{Writer: told.Writer, Id: told.Threads[0].Id}
	step := func(op object) {
		t.Helper()
		owner.send(colabschema.PageOp{Edit: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{op}}}})
		owner.changed()
	}
	step(object{"op": "delete", "id": id(typedBlock)})
	told = next(g)
	if len(told.Threads) != 0 {
		t.Fatalf("%+v", told)
	}
	for n, c := range []page.GuestComment{
		{Thread: &thread, Body: "x"}, {Block: id(typedBlock), Body: "x"},
		{Message: id(90), Revision: "1", Body: "x"}, {Message: id(90), Revision: "1", Delete: true},
	} {
		if answer := g.comment(91+n, c); answer["code"] != "COLAB_INVALID" {
			t.Errorf("%d: %v", n, answer)
		}
	}
	step(object{"op": "restore", "id": id(typedBlock)})
	told = next(g)
	if len(told.Threads) != 1 || told.Threads[0].Anchor.Quote == nil {
		t.Fatalf("%+v", told)
	}
	step(object{"op": "text", "id": id(typedBlock), "base": "Start.", "set": "Other words."})
	late := f.guestTab(t)
	late.join()
	told = next(late)
	if len(told.Threads) != 1 || told.Threads[0].Anchor.Quote != nil || told.Threads[0].Comments[0].Body != "Look" {
		t.Fatalf("%+v", told)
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

// The app ends a guest's page for good on a 403, so a hub that is only
// starting, or cannot read its grants now, must not send one.
func TestAHubThatIsNotReadyDoesNotEndAGuestsPage(t *testing.T) {
	f := hubFixture(t)
	f.guestTab(t).join()
	ask := func(f *fixture) int {
		r := httptest.NewRequest("GET", guestPath, nil)
		r.Header = contextHeader(t, memberContext(guestMember, guestPhone))
		w := httptest.NewRecorder()
		f.ServeHTTP(w, r)
		return w.Code
	}
	f.Stop()
	must(t, <-f.done)
	next := serveAt(t, f.root, f.exe, "")
	if code := ask(next); code != 503 {
		t.Fatal("while it starts:", code)
	}
	must(t, next.StartHub(t.Context()))
	if code := ask(next); code != 204 {
		t.Fatal("after it started:", code)
	}
	r := httptest.NewRequest("GET", guestPath, nil)
	r.Header = contextHeader(t, memberContext(guestMember, guestPhone))
	over, cancel := context.WithCancel(t.Context())
	cancel()
	w := httptest.NewRecorder()
	next.ServeHTTP(w, r.WithContext(over))
	if w.Code != 503 {
		t.Fatal("a read that failed:", w.Code)
	}
}

func TestAHubKeepsItsPageStore(t *testing.T) {
	f := hubFixture(t)
	if _, err := f.prepareMove(t.Context(), f.root, f.exe, "", "off", nil); err == nil || !strings.Contains(err.Error(), "this space is a hub") {
		t.Fatal(err)
	}
	if hub, err := f.owner.Store.Hub(t.Context()); err != nil || !hub {
		t.Fatal(hub, err)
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
	if err := f.guestComment(t.Context(), d, grant, id(95), page.GuestComment{Block: id(typedBlock), Body: "late"}); err != colabstore.ErrDenied {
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

// sendingThreads reports that a guest's comment update waits for its tab. An
// update that has not got so far ends by itself when the hub stops.
func sendingThreads() bool {
	stacks := make([]byte, 1<<20)
	stacks = stacks[:runtime.Stack(stacks, true)]
	return slices.ContainsFunc(strings.Split(string(stacks), "\n\n"), func(one string) bool {
		return strings.Contains(one, "(*guestPeer).tellThreads") && strings.Contains(one, "sync.(*Mutex).Lock")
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
	deadline := time.Now().Add(receiveWait)
	for !sendingThreads() {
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
	empty, err := os.MkdirTemp("/tmp", "cs-")
	must(t, err)
	t.Cleanup(func() { must(t, colabpages.RemoveAll(empty)) })
	key, err := os.ReadFile(report.KeyFile)
	must(t, err)
	must(t, os.Rename(filepath.Join(to, "colab"), filepath.Join(empty, "colab")))
	must(t, os.Mkdir(empty+".keys", 0o700))
	must(t, os.WriteFile(filepath.Join(empty+".keys", filepath.Base(report.KeyFile)), key, 0o600))
	restored := serveAt(t, empty, f.exe, "")
	if hub, err := restored.owner.Store.Hub(t.Context()); err != nil || hub {
		t.Fatal("the copy is still a hub", err)
	}
	must(t, restored.allowGuests(t.Context()))
	if _, code := restored.dialGuest(t, memberContext(guestMember, guestPhone)); code != 403 {
		t.Fatal(code)
	}
	if list, err := restored.owner.Pages.Guests().Guests(t.Context()); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
	f.guestTab(t) // the one that was copied goes on
}
