package serve

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// memberSessions supplies already authenticated principals at Remote's
// Sessions boundary. The real mount projects them onto its private socket.
type memberSessions map[string]session.Admitted

func (m memberSessions) ContextFor(_ context.Context, cookie, requested *string) (session.Admitted, bool) {
	if cookie == nil || requested != nil {
		return session.Admitted{}, false
	}
	a, ok := m[*cookie]
	return a, ok
}

// Only this test supplies page grants. They are deliberately independent
// of both Remote session roles and the legacy signed membership history.
type memberMount struct {
	*fixture
	mu    sync.RWMutex
	roles map[[2]string]string
}

func (f *memberMount) role(_ context.Context, member, page string) (string, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.roles[[2]string{member, page}], nil
}

func (f *memberMount) setRole(member, page, role string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := [2]string{member, page}
	if role == "" {
		delete(f.roles, key)
	} else {
		f.roles[key] = role
	}
}

func (f *memberMount) changeGrant(member, page, role string) {
	f.writer.Lock()
	defer f.writer.Unlock()
	f.hub.Lock()
	defer f.hub.Unlock()
	f.setRole(member, page, role)
	f.endMemberPeers(member, page)
}

func memberFixture(t *testing.T) (*memberMount, *httptest.Server, string) {
	t.Helper()
	f := &memberMount{fixture: start(t), roles: map[[2]string]string{
		{id(70), id(1)}: "viewer",
		{id(70), id(9)}: "editor",
		{id(71), id(1)}: "editor",
		{id(71), id(8)}: "editor",
		{id(72), id(1)}: "editor",
	}}
	f.create(t)
	f.otherPage(t, 8)
	f.otherPage(t, 9)

	// A test-only extension endpoint on its own Unix socket. The shipped
	// --listen gate, registration path and owner socket stay untouched.
	root, err := os.MkdirTemp("/tmp", "cm-")
	must(t, err)
	t.Cleanup(func() { must(t, os.RemoveAll(root)) })
	dir := filepath.Join(root, "colab")
	must(t, os.Mkdir(dir, 0700))
	path := filepath.Join(dir, "door.sock")
	l, err := net.Listen("unix", path)
	must(t, err)
	t.Cleanup(func() { l.Close() })
	must(t, os.Chmod(path, 0600))
	extension := &http.Server{Handler: http.HandlerFunc(f.memberProbe), ReadHeaderTimeout: requestWait}
	done := make(chan error, 1)
	go func() { done <- extension.Serve(l) }()
	t.Cleanup(func() {
		must(t, extension.Close())
		select {
		case err := <-done:
			if err != http.ErrServerClosed {
				t.Error(err)
			}
		case <-time.After(requestWait):
			t.Error("test mount did not stop")
		}
	})

	const prefix = "/r/abcdefghijklmnop"
	door := httptest.NewUnstartedServer(nil)
	host := door.Listener.Addr().String()
	origin := "https://" + host
	sessions := memberSessions{}
	principal := func(cookie string, n, member int, kind, device string) {
		sessions["tmt_door="+cookie] = session.Admitted{Session: session.NewState(time.Now), Context: session.DeviceContext{
			DeviceID: id(n), Origin: origin, GrantRevision: 1, Kind: device, Name: cookie,
			PublicKey: colabmodel.SigningPublicKey([32]byte{byte(n)}),
			MemberID:  id(member), MemberKind: kind, MemberRole: "user",
		}}
	}
	principal("a", 11, 70, "person", "browser")
	principal("a2", 12, 70, "person", "browser")
	principal("b", 13, 71, "person", "browser")
	principal("agent", 14, 72, "agent", "cli")
	// Mount only accepts a loopback HTTP origin today. Terminate TLS here,
	// validate the outer request, then forward its exact local equivalent.
	// The mount tunnel also requires a TCP connection after hijacking.
	inner := httptest.NewUnstartedServer(nil)
	target := &url.URL{Scheme: "http", Host: inner.Listener.Addr().String()}
	m := mount.New(mount.Config{Root: root, Prefix: prefix, Origin: target.String(), Sessions: sessions})
	inner.Config.Handler = m
	inner.Start()
	t.Cleanup(inner.Close)
	proxy := httputil.NewSingleHostReverseProxy(target)
	door.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sites := r.Header.Values("Origin")
		if r.TLS == nil || r.Host != host || len(sites) > 1 || len(sites) == 1 && sites[0] != origin {
			deny(w, 403)
			return
		}
		if len(sites) == 1 {
			r.Header.Set("Origin", target.String())
		}
		r.Host = target.Host
		proxy.ServeHTTP(w, r)
	})
	door.TLS = &tls.Config{MinVersion: tls.VersionTLS13}
	door.StartTLS()
	t.Cleanup(door.Close)
	t.Cleanup(m.Shutdown)
	return f, door, door.URL + prefix + "/x/colab/"
}

// memberProbe exposes the production role decisions and socket lifecycle,
// without granting permission to issue keys, load ciphertext or save edits.
func (f *memberMount) memberProbe(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/renderer.html" || r.URL.Path == "/mockup-renderer.html" {
		// Both are public assets, including to an unpaired reader.
		r.Header.Del("Tmt-Device-Context")
		f.ServeHTTP(w, r)
		return
	}
	action, page, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
	if !ok || action == "api" {
		f.ServeHTTP(w, r)
		return
	}
	page, epoch, explicit := strings.Cut(page, "/")
	if !explicit {
		epoch = "1"
	}
	p := &peer{server: f.Server, pageRole: f.role, scope: scope{Space: f.Space(), Page: page, Epoch: epoch}}
	if strict([]byte(r.Header.Get("Tmt-Device-Context")), &p.device) != nil || p.device.MemberID == "" {
		deny(w, 403)
		return
	}
	f.hub.Lock()
	var err error
	switch action {
	case "comment", "answer":
		err = p.admitAppend(r.Context(), p.scope, colabstore.Own)
	case "content":
		err = p.admitAppend(r.Context(), p.scope, colabstore.Content)
	default:
		err = p.admitFrame(r.Context(), frame{scope: p.scope, Type: action})
	}
	if err != nil {
		f.hub.Unlock()
		deny(w, 403)
		return
	}
	if r.Header.Get("Upgrade") == "" {
		f.hub.Unlock()
		respond(w, 200, object{"memberId": p.device.MemberID})
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		f.hub.Unlock()
		return
	}
	p.conn = conn
	f.peers[p] = true
	f.tunnels.Add(1)
	f.hub.Unlock()
	defer func() {
		conn.CloseNow()
		f.hub.Lock()
		delete(f.peers, p)
		f.hub.Unlock()
		f.tunnels.Done()
	}()
	for {
		_, msg, err := conn.Read(r.Context())
		if err != nil {
			return
		}
		op := frame{scope: p.scope, Type: string(msg), Device: p.device.ID}
		// Exercise real subscription and delivery. Writes stop at admission.
		switch op.Type {
		case "subscribe", "awareness":
			err = p.handle(r.Context(), op)
		default:
			err = p.admitFrame(r.Context(), op)
		}
		if err != nil {
			msg = []byte("denied")
		}
		if conn.Write(r.Context(), websocket.MessageText, msg) != nil {
			return
		}
	}
}

func TestMemberGrantCannotOverridePagePolicy(t *testing.T) {
	f := start(t)
	f.create(t)
	pub := colabmodel.SigningPublicKey([32]byte{13})
	p := &peer{server: f.Server, device: colabstore.DeviceContext{
		ID: id(13), Kind: "browser", Origin: "https://team.example", Revision: 1,
		PublicKey: encode(pub[:]), MemberID: id(71), MemberKind: "person", MemberRole: "owner", Owner: true,
	}}
	sc := scope{Space: f.Space(), Page: id(1), Epoch: "1"}
	check := func(op string, want error) {
		t.Helper()
		if err := p.admitFrame(t.Context(), frame{scope: sc, Type: op}); err != want {
			t.Fatalf("%s: got %v, want %v", op, err, want)
		}
	}
	check("hello", colabstore.ErrDenied) // No grant provider in the shipped serve.
	p.pageRole = func(context.Context, string, string) (string, error) { return "editor", context.Canceled }
	check("save", context.Canceled)
	p.pageRole = func(context.Context, string, string) (string, error) { return "owner", nil }
	check("hello", colabstore.ErrDenied)
	p.pageRole = func(context.Context, string, string) (string, error) { return "editor", nil }
	check("save", nil)
	check("compact", colabstore.ErrDenied)
	f.manage(t, "page.archive", object{"pageId": id(1)})
	check("hello", nil)
	check("save", colabstore.ErrDenied)
	f.manage(t, "page.unarchive", object{"pageId": id(1)})
	check("save", nil)
	f.manage(t, "page.delete", object{"pageId": id(1)})
	check("hello", colabstore.ErrDenied)
}

func TestTwoMembersOverHTTPS(t *testing.T) {
	f, door, base := memberFixture(t)
	client := &http.Client{Transport: door.Client().Transport, Timeout: requestWait}
	request := func(cookie, path string, want int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), "GET", base+path, nil)
		must(t, err)
		req.Header.Set("Cookie", "tmt_door="+cookie)
		req.Header.Set("Tmt-Device-Context", "untrusted")
		resp, err := client.Do(req)
		must(t, err)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		must(t, err)
		if resp.StatusCode != want || resp.TLS == nil || resp.TLS.Version != tls.VersionTLS13 {
			t.Fatalf("%s %s status %d, want %d over TLS 1.3", cookie, path, resp.StatusCode, want)
		}
		if strings.HasSuffix(path, "renderer.html") {
			h := resp.Header
			csp := h.Get("Content-Security-Policy")
			if csp != rendererPolicy || !strings.Contains(csp, "sandbox allow-scripts") || strings.Contains(csp, "allow-same-origin") || !strings.Contains(csp, "connect-src 'none'") || h.Get("Referrer-Policy") != "no-referrer" || h.Get("X-Content-Type-Options") != "nosniff" {
				t.Fatal("missing renderer isolation", path)
			}
		}
		return string(body)
	}
	for _, cookie := range []string{"a", "b"} {
		for _, asset := range []string{"renderer.html", "mockup-renderer.html"} {
			request(cookie, asset, 200)
		}
		request(cookie, "api/session", 403)
		request(cookie, "compact/"+id(1), 403)
	}
	for cookie, member := range map[string]int{"a": 70, "b": 71, "agent": 72} {
		if got := request(cookie, "hello/"+id(1), 200); !strings.Contains(got, id(member)) {
			t.Fatal("wrong member", got)
		}
	}
	request("unknown", "hello/"+id(1), 403)
	request("a", "hello/"+id(8), 403)
	request("b", "hello/"+id(8), 200)
	request("b", "hello/"+id(1)+"/2", 403)
	request("a", "save/"+id(1), 403)
	request("a", "content/"+id(1), 403)
	request("a", "comment/"+id(1), 403)
	request("b", "save/"+id(1), 200)
	request("b", "answer/"+id(1), 200)
	request("agent", "save/"+id(1), 200)
	request("agent", "comment/"+id(1), 403)
	request("agent", "answer/"+id(1), 403)
	dial := func(cookie string, page int) *websocket.Conn {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), requestWait)
		defer cancel()
		h := http.Header{"Cookie": {"tmt_door=" + cookie}, "Origin": {door.URL}}
		c, _, err := websocket.Dial(ctx, "wss"+strings.TrimPrefix(base, "https")+"hello/"+id(page), &websocket.DialOptions{HTTPClient: door.Client(), HTTPHeader: h})
		must(t, err)
		t.Cleanup(func() { c.CloseNow() })
		return c
	}
	probe := func(c *websocket.Conn, action, want string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), requestWait)
		defer cancel()
		must(t, c.Write(ctx, websocket.MessageText, []byte(action)))
		_, msg, err := c.Read(ctx)
		must(t, err)
		if string(msg) != want {
			t.Fatalf("%s returned %q", action, msg)
		}
	}
	other, unrelated := dial("b", 1), dial("a", 9)
	// Missed invalidation must not authorize another frame on an open socket.
	f.setRole(id(70), id(9), "viewer")
	probe(unrelated, "save", "denied")
	probe(unrelated, "hello", "hello")
	f.setRole(id(70), id(9), "")
	probe(unrelated, "hello", "denied")
	f.setRole(id(70), id(9), "editor")
	probe(unrelated, "save", "save")
	probe(other, "subscribe", "subscribe")
	probe(other, "save", "save")
	save := "denied"
	for _, role := range []string{"editor", "commenter", ""} {
		a, second := dial("a", 1), dial("a2", 1)
		probe(a, "save", save)
		probe(a, "subscribe", "subscribe")
		probe(a, "awareness", "awareness")
		if got := receive(t, other, "awareness"); got["device"] != id(11) || got["page"] != id(1) {
			t.Fatal("unexpected awareness", got)
		}
		probe(second, "hello", "hello")
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		f.changeGrant(id(70), id(1), role)
		for _, c := range []*websocket.Conn{a, second} {
			if _, _, err := c.Read(ctx); err == nil || ctx.Err() != nil {
				cancel()
				t.Fatalf("grant %q: affected socket did not close within one second: %v", role, err)
			}
		}
		cancel()
		probe(unrelated, "save", "save")
		probe(other, "save", "save")
		if role == "" {
			// No epoch change or Remote revocation can explain this refusal.
			request("a", "hello/"+id(1), 403)
			request("b", "hello/"+id(1), 200)
			continue
		}
		request("a", "comment/"+id(1), 200)
		want := 403
		save = "denied"
		if role == "editor" {
			want = 200
			save = "save"
		}
		request("a", "save/"+id(1), want)
		request("a", "content/"+id(1), want)
	}
}
