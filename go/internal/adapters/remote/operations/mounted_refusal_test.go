package operations

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// Run the sessions.rs rows on the production door, signed admission and mount.
// Only the extension socket and clock are fixtures.
type mountedDoor struct {
	*ownerDoor
	server                 *door.Door
	client                 *http.Client
	mounts                 *mount.Mounts
	ops                    *Operations
	clock                  *testClock
	blockEvent             atomic.Bool
	holdEvent, eventClosed chan struct{}
	events                 atomic.Int64
	limit                  atomic.Int64
	origin                 string
	root                   string       // the state root the door mounts Colab from
	extension              net.Listener // the fixture at Colab's socket; close it to bind another
}

// Door.Run can enter session maintenance before the first request. The
// fixture opens a separate SQLite connection, so take the same store lock
// as maintenance for the full lifetime of each raw read or write.
func (h *mountedDoor) oracle(query string, values ...any) {
	h.t.Helper()
	if err := h.sessions.WithStoreOnly(func(*remotestore.Store) error {
		h.ownerDoor.oracle(query, values...)
		return nil
	}); err != nil {
		h.t.Fatal(err)
	}
}

func (h *mountedDoor) count(query string, values ...any) int {
	h.t.Helper()
	var n int
	if err := h.sessions.WithStoreOnly(func(*remotestore.Store) error {
		n = h.ownerDoor.count(query, values...)
		return nil
	}); err != nil {
		h.t.Fatal(err)
	}
	return n
}

const testPrefix = "/r/abcdefghijklmnop"
const mountPath = testPrefix + "/x/colab/"

func loopback(t *testing.T, kind string, limit int) *mountedDoor {
	t.Helper()
	return loopbackWithCore(t, kind, limit, nil)
}
func loopbackWithCore(t *testing.T, kind string, limit int, core *coreFixture) *mountedDoor {
	clock := &testClock{now: time.Now()}
	d := newOwnerDoor(t, doorOptions{kind: kind, scopes: supportedScopes[:4], clock: clock.Now})
	h := &mountedDoor{ownerDoor: d, clock: clock, holdEvent: make(chan struct{}, 1), eventClosed: make(chan struct{}, 1)}
	h.limit.Store(int64(limit))
	admission, err := door.Admit(d.root)
	if err != nil {
		t.Fatal(err)
	}
	server, err := admission.Loopback(0)
	if err != nil {
		t.Fatal(err)
	}
	h.server = server
	h.client = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 10 * time.Second}
	h.origin = server.Origin
	if kind == "browser" {
		d.grant.Origin = h.origin
		d.oracle("UPDATE grants SET origin=?", h.origin)
	}
	d.sessions = session.New(session.Config{MachineID: d.id, WindowID: d.window, DoorOrigin: h.origin, CookiePath: testPrefix + "/x/", Key: d.machine, Store: d.store, Idle: session.Idle, Clock: clock.Now,
		SessionLimit: func() *int {
			n := int(h.limit.Load())
			if n <= 0 {
				return nil
			}
			return &n
		}})
	h.ops = New(nil, nil, 65536, NewDevices(d.sessions, nil))
	if core != nil {
		ops := core.operations()
		ops.management = h.ops.management
		h.ops = ops
	}
	dir, err := os.MkdirTemp("/tmp", "m6-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	if err := os.Mkdir(filepath.Join(dir, "colab"), 0700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "colab", "door.sock")
	l, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}
	h.root, h.extension = dir, l
	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		defer wg.Wait()
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			wg.Add(1)
			go func() {
				defer wg.Done()
				defer c.Close()
				c.SetDeadline(time.Now().Add(10 * time.Second))
				reader := bufio.NewReader(c)
				r, err := http.ReadRequest(reader)
				if err != nil {
					return
				}
				if r.Header.Get("Upgrade") == "websocket" {
					io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
					io.Copy(c, reader)
					return
				}
				if r.Header.Get("Tmt-Device-Event") == "1" {
					io.Copy(io.Discard, r.Body)
					if h.blockEvent.CompareAndSwap(true, false) {
						h.holdEvent <- struct{}{}
						io.Copy(io.Discard, c)
						h.eventClosed <- struct{}{}
						return
					}
					if h.events.Add(1) == 1 {
						io.WriteString(c, "HTTP/1.1 503 Unavailable\r\nContent-Length: 0\r\n\r\n")
						return
					}
				}
				body := r.Header.Get("Tmt-Device-Context")
				fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(body), body)
			}()
		}
	}()
	routes, err := door.NewRoutes(65536, testPrefix)
	if err != nil {
		t.Fatal(err)
	}
	routes.WithSessions(d.sessions).WithMessages(session.NewMessageService(d.sessions, 65536, h.ops))
	site := door.NewSite(routes, mount.Config{Root: dir, Origin: h.origin, Prefix: testPrefix, Sessions: d.sessions}, nil)
	h.mounts = site.Mounts
	if core != nil {
		site.Reads = door.NewReads(filepath.Join(core.root, "tmt"))
	}
	ctx, cancel := context.WithCancel(context.Background())
	exit := make(chan error, 1)
	go func() { exit <- server.Run(ctx, site) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-exit:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("door did not stop")
		}
		l.Close()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("fixture tunnel did not exit")
		}
	})
	return h
}

type tab struct {
	id, cookie string
	state      *session.State
}

func (h *mountedDoor) exchange(wire map[string]any, site, cookie string, want int) (map[string]any, string) {
	h.t.Helper()
	r, err := http.NewRequestWithContext(h.t.Context(), "POST", h.origin+testPrefix+"/append", bytes.NewReader(encode(h.t, wire)))
	if err != nil {
		h.t.Fatal(err)
	}
	r.Header.Set("Content-Type", "application/json")
	if site != "" {
		r.Header.Set("Origin", site)
	}
	if cookie != "" {
		r.Header.Set("Cookie", cookie)
	}
	res, err := h.client.Do(r)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	if err != nil || res.StatusCode != want {
		h.t.Fatalf("append got %d %s want %d %v", res.StatusCode, body, want, err)
	}
	set := res.Header.Get("Set-Cookie")
	if want != 200 {
		if set != "" || want == 404 && string(body) != "{}" {
			h.t.Fatal("non-opaque refusal")
		}
		return nil, ""
	}
	return h.verifyReply(h.reply(body), wire), set
}
func (h *mountedDoor) opening() map[string]any {
	return h.wire("new", 0, "session.open", encode(h.t, object_("clientNonce", strings.ReplaceAll(remoteprotocol.NewID(), "-", ""))))
}
func (h *mountedDoor) tab() tab {
	h.t.Helper()
	answer, set := h.exchange(h.opening(), h.origin, "", 200)
	cookie, attrs, ok := strings.Cut(set, "; ")
	if !ok || attrs != "Path="+testPrefix+"/x/; HttpOnly; SameSite=Strict" || !strings.HasPrefix(cookie, "tmt_door=") {
		h.t.Fatalf("open %v %q", answer, set)
	}
	current, ok := h.sessions.Context(h.t.Context(), &cookie)
	if !ok {
		h.t.Fatal("no context")
	}
	return tab{answer["sessionId"].(string), cookie, current.Session}
}
func (h *mountedDoor) connect(cookie, id string, status int) net.Conn {
	h.t.Helper()
	c, err := net.DialTimeout("tcp", h.server.Addr().String(), time.Second)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(4 * time.Second))
	target := mountPath + "live"
	if id != "" {
		target += "?tmt-session=" + id
	}
	fmt.Fprintf(c, "GET %s HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nCookie: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n", target, h.server.Addr(), h.origin, cookie)
	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		h.t.Fatal(err)
	}
	if res.StatusCode != status {
		h.t.Fatalf("upgrade got %d want %d", res.StatusCode, status)
	}
	if status != 101 {
		if status == 503 && res.Header.Get("Retry-After") != "5" {
			h.t.Fatal("missing retry bound")
		}
		res.Body.Close()
		c.Close()
	}
	return c
}
func (h *mountedDoor) attach(tab tab) net.Conn { return h.connect(tab.cookie, tab.id, 101) }
func (h *mountedDoor) advance(d time.Duration) {
	h.clock.Advance(d)
	if err := h.sessions.Maintain(h.t.Context()); err != nil {
		h.t.Fatal(err)
	}
}
func TestLoopbackRefusesInvalidOpenAndReplay(t *testing.T) {
	for _, kind := range []string{"wrong key", "unsigned", "stale", "future", "unknown device", "old window", "wrong session", "missing nonce", "extra field", "missing origin", "other port", "cookie", "replay"} {
		t.Run(kind, func(t *testing.T) {
			h := loopback(t, "browser", 0)
			wire := h.opening()
			site := h.origin
			status := 404
			cookie := ""
			good := h.reply(encode(t, wire))
			switch kind {
			case "wrong key":
				_, wrong, err := ed25519.GenerateKey(nil)
				if err != nil {
					t.Fatal(err)
				}
				saved := h.key
				h.key = wrong
				h.resign(wire)
				h.key = saved
			case "unsigned":
				wire["signature"] = remoteprotocol.EncodeBase64URL(make([]byte, 64))
			case "stale", "future":
				delta := -61 * time.Second
				if kind == "future" {
					delta = -delta
				}
				wire["timestampMs"] = uint64(time.Now().Add(delta).UnixMilli())
				h.resign(wire)
			case "unknown device":
				wire["clientId"] = remoteprotocol.NewID()
				h.resign(wire)
			case "old window":
				wire["windowId"] = remoteprotocol.NewID()
				h.resign(wire)
			case "wrong session":
				wire["sessionId"] = remoteprotocol.NewID() // edit the signed control, as in the native row
			case "missing nonce":
				wire["payload"] = "e30"
				h.resign(wire)
			case "extra field":
				wire["extra"] = 1
			case "missing origin":
				site = ""
			case "other port":
				site = "http://127.0.0.1:1"
			case "cookie":
				cookie = h.tab().cookie
				status = 400
			case "replay":
				h.exchange(wire, site, "", 200)
			}
			h.exchange(wire, site, cookie, status)
			if kind != "replay" {
				if _, set := h.exchange(good, h.origin, "", 200); set == "" {
					t.Fatal("failed open consumed nonce")
				}
			}
		})
	}
}
func TestEndedGrantNeverDisclosesToUnverifiedOpen(t *testing.T) {
	for _, kind := range []string{"policy", "key", "deleted", "nonce", "window", "timestamp", "origin", "ordinary", "budget"} {
		t.Run(kind, func(t *testing.T) {
			h := loopback(t, "browser", 0)
			h.oracle("UPDATE grants SET disabled=1")
			wire := h.opening()
			site := h.origin
			switch kind {
			case "policy":
				h.oracle("UPDATE grants SET agents='invalid'")
			case "key":
				h.oracle("UPDATE grants SET public_key=zeroblob(32)")
			case "deleted":
				h.oracle("DELETE FROM member_machines")
				h.oracle("DELETE FROM grants")
			case "nonce":
				wire["payload"] = "e30"
				h.resign(wire)
			case "window":
				wire["windowId"] = remoteprotocol.NewID()
				h.resign(wire)
			case "timestamp":
				wire["timestampMs"] = uint64(time.Now().Add(-61 * time.Second).UnixMilli())
				h.resign(wire)
			case "origin":
				site = "http://127.0.0.1:1"
			case "ordinary":
				wire = h.wire(remoteprotocol.NewID(), 1, "capabilities", []byte("{}"))
			case "budget":
				h.oracle("INSERT INTO budgets VALUES (?,'call',?,120)", h.grant.ClientID, time.Now().UnixMilli())
			}
			h.exchange(wire, site, "", 404)
			if h.count("SELECT count(*) FROM sessions") != 0 {
				t.Fatal("proof created session")
			}
			if kind == "budget" {
				h.oracle("UPDATE budgets SET used=119")
				got, set := h.exchange(wire, site, "", 200)
				if path(got, "error", "code") != "REMOTE_DEVICE_REVOKED" || set != "" {
					t.Fatal(got, set)
				}
				h.exchange(wire, site, "", 404)
				old := h.grant.ClientID
				h.grant.ClientID = remoteprotocol.NewID()
				if _, err := h.store.CommitGrant(t.Context(), h.grant, remoteprotocol.NewID(), [32]byte{}); err != nil {
					t.Fatal(err)
				}
				if h.tab().cookie == "" || old == h.grant.ClientID {
					t.Fatal("re-pair reused identity")
				}
			}
		})
	}
}
func TestLoopbackSignedRetainedGrantProofConsumesNonce(t *testing.T) {
	for _, kind := range []string{"revoked", "expired", "both"} {
		t.Run(kind, func(t *testing.T) {
			h := loopback(t, "browser", 0)
			expected := "REMOTE_DEVICE_REVOKED"
			if kind != "expired" {
				h.oracle("UPDATE grants SET disabled=1")
			} else {
				expected = "REMOTE_GRANT_EXPIRED"
			}
			if kind != "revoked" {
				h.oracle("UPDATE grants SET expires_at_ms=1")
			}
			wire := h.opening()
			got, set := h.exchange(wire, h.origin, "", 200)
			if path(got, "error", "code") != expected || got["sessionId"] != "new" || set != "" || h.count("SELECT count(*) FROM sessions") != 0 {
				t.Fatal(got, set)
			}
			h.exchange(wire, h.origin, "", 404)
		})
	}
}
func TestAttachedCapAndTransportCapacityRefuseBeforeAdmission(t *testing.T) {
	h := loopback(t, "browser", 2)
	a := h.tab()
	b := h.tab()
	h.attach(a)
	h.attach(b)
	wire := h.opening()
	got, set := h.exchange(wire, h.origin, "", 200)
	if path(got, "error", "code") != "REMOTE_SESSION_LIMIT" || path(got, "error", "limit") != float64(2) || path(got, "error", "settingsUrl") != h.origin+"/remote/settings" || set != "" {
		t.Fatal(got, set)
	}
	h.exchange(wire, h.origin, "", 404)
	if h.count("SELECT count(*) FROM sessions") != 2 || a.state.Ended() || b.state.Ended() {
		t.Fatal("refusal changed sessions")
	}
	for range 14 {
		h.attach(a)
	}
	h.connect(b.cookie, b.id, 503)
	h.connect(b.cookie, remoteprotocol.NewID(), 404)
}
func TestCookieCannotRecoverLostAuthority(t *testing.T) {
	for _, kind := range []string{"revoke", "revision", "expiry", "stop", "idle"} {
		t.Run(kind, func(t *testing.T) {
			h := loopback(t, "browser", 0)
			a := h.tab()
			c := h.attach(a)
			b := h.tab()
			h.advance(61 * time.Second)
			if !b.state.Ended() || a.state.Ended() {
				t.Fatal("expected alias rebind")
			}
			if _, ok := h.sessions.Context(t.Context(), &b.cookie); !ok {
				t.Fatal("alias did not follow survivor")
			}
			var err error
			switch kind {
			case "revoke":
				_, err = h.store.Revoke(t.Context(), h.grant.ClientID)
			case "revision":
				_, err = h.store.SetTalk(t.Context(), h.grant.ClientID, true)
			case "expiry":
				h.oracle("UPDATE grants SET expires_at_ms=1")
			case "stop":
				h.sessions.Shutdown(t.Context())
			case "idle":
				h.advance(session.Idle + time.Second)
			}
			if err != nil {
				t.Fatal(err)
			}
			h.advance(2 * time.Second)
			if _, ok := h.sessions.Context(t.Context(), &b.cookie); ok {
				t.Fatal("stale alias")
			}
			h.connect(b.cookie, a.id, 404)
			requireClosed(t, c)
			h.get(b.cookie, shellPath, 404)
		})
	}
}
func TestLoopbackMissingTalkBeforeOperationOwnership(t *testing.T) {
	for _, kind := range []string{"browser", "cli"} {
		t.Run(kind, func(t *testing.T) {
			h := loopback(t, kind, 0)
			site := h.origin
			if kind == "cli" {
				site = ""
			}
			opened, _ := h.exchange(h.opening(), site, "", 200)
			id := opened["sessionId"].(string)
			read, _ := h.exchange(h.wire(id, 1, "capabilities", []byte("{}")), site, "", 200)
			if read["error"] != nil {
				t.Fatal(read)
			}
			wire := h.sendWire(id, 2, remoteprotocol.NewID(), remoteprotocol.NewID(), "denied")
			got, _ := h.exchange(wire, site, "", 200)
			if path(got, "error", "code") != "REMOTE_SCOPE_DENIED" || path(got, "error", "scope") != "talk" || path(got, "error", "settingsUrl") != h.origin+"/remote/settings" || h.count("SELECT count(*) FROM operations") != 0 {
				t.Fatal(got)
			}
		})
	}
}

// Exercise the shared transport against the fixture mount. The public
// network binding keeps Colab disabled until GUI approves page-role changes.
func TestNetworkMemberRevocationClosesMountedTransport(t *testing.T) {
	ctx := t.Context()
	h := loopback(t, "browser", 0)
	tab := h.tab()
	conn := h.attach(tab)
	member, err := h.store.ResolveMember(ctx, h.grant.ClientID)
	if err != nil {
		t.Fatal(err)
	}
	devices := NewDevices(h.sessions, nil)
	deadline := time.Now().Add(time.Second)
	_, err = devices.Terminal(ctx, func(s *remotestore.Store) (remotestore.Change, error) {
		return s.TerminalMember(ctx, member.Target(), "revoke", "", false)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.SetReadDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	var b [1]byte
	if n, err := conn.Read(b[:]); n != 0 || err != io.EOF || time.Now().After(deadline) {
		t.Fatalf("member tunnel still open: %d %v", n, err)
	}
	if !tab.state.Ended() {
		t.Fatal("session did not end")
	}
	if _, ok := h.sessions.Context(ctx, &tab.cookie); ok {
		t.Fatal("cookie survived member revocation")
	}
}
