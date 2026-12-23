package serve

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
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
	g.send(colabschema.PageOp{Edit: object{"kind": "blocks", "body": object{"ops": []any{object{"op": "insert", "id": id(30), "type": "mockup", "parent": "root", "props": object{"markup": "<p>x</p>"}}}}}})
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

func TestAGuestAsksForNothingElse(t *testing.T) {
	f := hubFixture(t)
	f.otherPage(t, 9)
	f.guestTab(t).join()
	h := contextHeader(t, memberContext(guestMember, guestPhone))
	want := string(f.request(t, "GET", "/api/guest", nil, h, 403))
	for _, path := range []string{"/api/pages", "/api/pages/" + id(1), "/api/pages/" + id(9), "/api/pages/" + id(98), "/api/templates", "/api/serve-release", "/api/devices/register", "/api/events", "/sync", "/api/guest/x"} {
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
