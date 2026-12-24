package mount

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestMain(m *testing.M) { os.Exit(clitest.RunGuarded(m, false)) }

const prefix = "/r/abcdefghijklmnop"
const base = prefix + "/x/colab/"
const origin = "http://127.0.0.1:32100"
const good = "HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\nhello"
const upgrade = "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n"

type fixture struct {
	*Mounts
	t        *testing.T
	socket   string
	listener *net.UnixListener
	requests chan *http.Request
	done     chan struct{}
	mu       sync.Mutex
	reply    func(net.Conn, *http.Request)
}

func setup(t *testing.T, config Config) *fixture {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "r6-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	dir := filepath.Join(root, "colab")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "door.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	if err := os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}
	config.Root = root
	config.Prefix = prefix
	if config.Origin == "" {
		config.Origin = origin
	}
	f := &fixture{Mounts: New(config), t: t, socket: socket, listener: listener, requests: make(chan *http.Request, 100), done: make(chan struct{})}
	f.answer(good)
	go func() {
		defer close(f.done)
		var workers sync.WaitGroup
		defer workers.Wait()
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			workers.Add(1)
			go func() {
				defer workers.Done()
				defer c.Close()
				c.SetDeadline(time.Now().Add(4 * time.Second))
				r, err := http.ReadRequest(bufio.NewReader(c))
				if err != nil {
					return
				}
				f.mu.Lock()
				reply := f.reply
				f.mu.Unlock()
				reply(c, r)
			}()
		}
	}()
	t.Cleanup(func() {
		f.Shutdown()
		listener.Close()
		select {
		case <-f.done:
		case <-time.After(5 * time.Second):
			t.Error("unjoined upstream")
		}
	})
	return f
}
func (f *fixture) respond(fn func(net.Conn, *http.Request)) {
	f.respondOnHead(func(c net.Conn, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(data))
		f.requests <- r
		fn(c, r)
	})
}
func (f *fixture) respondOnHead(fn func(net.Conn, *http.Request)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reply = fn
}
func (f *fixture) answer(raw string) {
	f.respond(func(c net.Conn, _ *http.Request) { io.WriteString(c, raw) })
}
func (f *fixture) seen() *http.Request {
	f.t.Helper()
	select {
	case r := <-f.requests:
		return r
	case <-time.After(time.Second):
		f.t.Fatal("no forwarded request")
		return nil
	}
}
func request(method, path, site string) *http.Request {
	r := httptest.NewRequest(method, path, nil)
	r.Host = strings.TrimPrefix(origin, "http://")
	if site != "" {
		r.Header.Set("Origin", site)
	}
	return r
}
func ws(path string) *http.Request {
	r := request("GET", path, origin)
	r.Header.Set("Connection", "Upgrade")
	r.Header.Set("Upgrade", "websocket")
	return r
}
func (f *fixture) call(r *http.Request) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.ServeHTTP(w, r)
	return w
}
func (f *fixture) deny(r *http.Request, want int) {
	f.t.Helper()
	got := f.call(r)
	if got.Code != want || got.Body.String() != "{}" || got.Header().Get("Location") != "" || got.Header().Get("Set-Cookie") != "" {
		f.t.Fatalf("%s %s: %d %q, want %d", r.Method, r.RequestURI, got.Code, got.Body.String(), want)
	}
}
func TestRejectsBeforeConnecting(t *testing.T) {
	f := setup(t, Config{})
	for _, row := range []struct {
		method, path, site string
		status             int
	}{
		{"POST", base, "", 403}, {"POST", base, "null", 403}, {"POST", base, "http://localhost:32100", 403},
		{"GET", base, "https://wrong.invalid", 403}, {"GET", prefix + "/x/colab", "", 404}, {"GET", prefix + "/x/Colab/", "", 404},
		{"GET", prefix + "/x/unknown/", "", 404}, {"GET", prefix + "/x/", "", 404}, {"GET", "/x/colab/", "", 404}, {"GET", "/x/", "", 404},
		{"OPTIONS", base, origin, 404}, {"GET", prefix + "/append", "", 404}, {"GET", base + "objects/read/abc", "", 404},
		{"GET", base + "?tmt-session=00000000-0000-4000-8000-000000000004", "", 404},
		{"GET", prefix + "/x/-/shell", "", 404}, {"GET", prefix + "/x/-/shell/", "", 404},
		{"GET", prefix + "/x/-/diagnostics", "", 404},
	} {
		t.Run(row.method+row.path+row.site, func(t *testing.T) { f.deny(request(row.method, row.path, row.site), row.status) })
	}
	for _, path := range []string{".tmt", ".tmt/", ".tmt/remote/device-events", ".tmt/remote/describe", ".tmt/objects/confirm/id/key", ".tmt/other", "%2Etmt/remote/device-events", "%2etmt/remote/device-events", "/.tmt/remote/device-events", "./.tmt/remote/device-events", "app/../other", "app/%2e%2E/other"} {
		for _, method := range []string{"GET", "POST", "PUT", "PATCH", "DELETE"} {
			t.Run(method+path, func(t *testing.T) {
				r := request(method, base+path, origin)
				r.Header.Set("Tmt-Device-Event", "1")
				r.Header.Set("Cookie", "tmt_door=owner")
				f.deny(r, 404)
			})
		}
	}
	for _, kind := range []string{"wrong host", "second origin", "cross-site", "missing origin", "invalid upgrade", "non-get upgrade", "body", "unbound session", "invalid session"} {
		t.Run(kind, func(t *testing.T) {
			r := ws(base)
			status := 403
			switch kind {
			case "wrong host":
				r.Host = "localhost:32100"
				status = 400
			case "second origin":
				r.Header.Add("Origin", origin)
				status = 400
			case "cross-site":
				r.Header.Set("Sec-Fetch-Site", "cross-site")
			case "missing origin":
				r.Header.Del("Origin")
			case "invalid upgrade":
				r.Header.Set("Upgrade", "other")
				status = 400
			case "non-get upgrade":
				r.Method = "POST"
				status = 404
			case "body":
				r = request("POST", base, origin)
				r.ContentLength = 65537
				status = 413
			case "unbound session":
				r = ws(base + "?tmt-session=00000000-0000-4000-8000-000000000004")
				status = 404
			case "invalid session":
				r = ws(base + "?tmt-session=bad")
				status = 404
			}
			f.deny(r, status)
		})
	}
	if len(f.requests) != 0 {
		t.Fatal("refusal reached extension")
	}
}

// The door cookie belongs to the door's own pages. Another page on this host
// (same-site, another port) can make the browser attach it, so only same-origin
// requests, a top-level navigation the person started, or a client without
// fetch metadata reach an authenticated route.
func TestAuthenticatedRoutesAdmitOnlySameOriginFetch(t *testing.T) {
	f := setup(t, Config{Sessions: pairedOwner(), Shell: func(context.Context, session.Admitted) ([]byte, error) { return []byte(`{}`), nil }})
	for _, row := range []struct {
		method, path string
		site         []string
		admitted     bool
	}{
		{"GET", base + "api", nil, true},
		{"GET", base + "api", []string{"same-origin"}, true},
		{"GET", base + "api", []string{"none"}, true},
		{"POST", base + "api", []string{"same-origin"}, true},
		{"GET", base + "api", []string{"same-site"}, false},
		{"GET", base + "api", []string{"cross-site"}, false},
		{"GET", base + "api", []string{"unknown"}, false},
		{"GET", base + "api", []string{"same-origin", "same-site"}, false},
		{"POST", base + "api", []string{"none"}, false},
		{"POST", base + "api", []string{"same-site"}, false},
		{"GET", prefix + "/x/-/shell", []string{"same-site"}, false},
		{"GET", prefix + "/x/-/shell", []string{"same-origin"}, true},
	} {
		t.Run(row.method+row.path+fmt.Sprint(row.site), func(t *testing.T) {
			r := request(row.method, row.path, origin)
			r.Header.Set("Cookie", "tmt_door=owner")
			for _, value := range row.site {
				r.Header.Add("Sec-Fetch-Site", value)
			}
			if !row.admitted {
				f.deny(r, 403)
				return
			}
			if got := f.call(r); got.Code != 200 {
				t.Fatal(got.Code, got.Body.String())
			}
			if strings.HasPrefix(row.path, base) {
				f.seen()
			}
		})
	}
	r := ws(base)
	r.Header.Set("Cookie", "tmt_door=owner")
	r.Header.Set("Sec-Fetch-Site", "same-site")
	f.deny(r, 403)
	if len(f.requests) != 0 {
		t.Fatal("refusal reached extension")
	}
}
func TestPublicEntryAdmissionNeverUsesAuthority(t *testing.T) {
	f := setup(t, Config{Sessions: noLookup{}})
	for _, path := range []string{"/read", "/read/", "/read/abc", "/read/abcd/", "/read/abcd/other", "/read/a.b_", "/read/.tmt", "/read/abcd?tmt-session=00000000-0000-4000-8000-000000000004", "/read/ab%63d", "/read/abcd?cap=secret", "/read/" + strings.Repeat("a", 65), "/read/éabc", "/p/abcd", "/colab/other"} {
		t.Run(path, func(t *testing.T) { f.deny(request("GET", path, ""), 404) })
	}
	for _, method := range []string{"POST", "HEAD", "PUT", "PATCH", "DELETE", "OPTIONS"} {
		t.Run(method, func(t *testing.T) { f.deny(request(method, "/read/abcd", ""), 404) })
	}
	for _, site := range []string{"null", "https://wrong.invalid"} {
		t.Run(site, func(t *testing.T) { f.deny(request("GET", "/read/abcd", site), 403) })
	}
	r := request("GET", "/read/abcd", "")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	f.deny(r, 403)
	f.deny(ws("/read/abcd"), 404)
	if len(f.requests) != 0 {
		t.Fatal("public refusal reached extension")
	}
}

type noLookup struct{}

func (noLookup) ContextFor(context.Context, *string, *string) (session.Admitted, bool) {
	panic("public route looked up session")
}

func TestUnsafeEndpointsNeverReceiveTraffic(t *testing.T) {
	for _, kind := range []string{"group socket", "group directory", "symlink socket", "symlink directory", "regular file", "missing", "no listener"} {
		t.Run(kind, func(t *testing.T) {
			f := setup(t, Config{})
			path := f.socket
			status := 404
			var err error
			switch kind {
			case "group socket":
				err = os.Chmod(path, 0660)
			case "group directory":
				err = os.Chmod(filepath.Dir(path), 0750)
			case "symlink directory", "symlink socket":
				if kind == "symlink directory" {
					path = filepath.Dir(path)
				}
				if err = os.Rename(path, path+".real"); err == nil {
					err = os.Symlink(path+".real", path)
				}
			case "regular file", "missing":
				if err = os.Rename(path, path+".real"); err == nil && kind == "regular file" {
					err = os.WriteFile(path, nil, 0600)
				}
			case "no listener":
				err = f.listener.Close()
				status = 503
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, target := range []string{base, "/read/known000", "/read/unknown0"} {
				f.deny(request("GET", target, ""), status)
			}
			if f.DeviceEvent(t.Context(), map[string]any{"type": "device.revoked"}) || len(f.requests) != 0 {
				t.Fatal("unsafe callback")
			}
			if _, err := f.Describe(t.Context(), "colab"); err == nil {
				t.Fatal("unsafe describe")
			}
		})
	}
}
func TestMalformedRepliesFailClosed(t *testing.T) {
	f := setup(t, Config{})
	for i, raw := range []string{
		"HTTP/1.1 200 OK\r\nCache-Control: public\r\nCache-Control: private\r\nContent-Length: 1\r\n\r\nx",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n0\r\n\r\n",
		"HTTP/1.1 200 OK\r\n\r\nunframed", "HTTP/1.1 100 Continue\r\nContent-Length: 0\r\n\r\n",
		"HTTP/1.1 200 OK\r\nContent-Length: 1\r\nContent-Length: 1\r\n\r\nx",
		"HTTP/1.1 200 OK\r\nContent-Length: 16777217\r\n\r\n",
		"HTTP/1.1 200 OK\r\nContent-Length: -1\r\n\r\n", upgrade, "garbage\r\n\r\n", "",
		"HTTP/1.0 200 OK\r\nContent-Length: 0\r\n\r\n",
		"HTTP/1.1 200 OK\r\nX: " + strings.Repeat("a", 8192) + "\r\n\r\n",
		"HTTP/1.1 200 OK\r\n" + strings.Repeat("Set-Cookie: a\r\n", 33) + "Content-Length: 0\r\n\r\n",
	} {
		t.Run(fmt.Sprint(i), func(t *testing.T) { f.answer(raw); f.deny(request("GET", base, ""), 502); f.seen() })
	}
	f.answer(upgrade)
	f.deny(request("GET", "/read/abcd", ""), 502)
}
func TestCallbackRefusals(t *testing.T) {
	f := setup(t, Config{})
	for _, status := range []int{101, 199, 300, 404, 503} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			f.answer(fmt.Sprintf("HTTP/1.1 %d Response\r\nContent-Length: 0\r\n\r\n", status))
			if f.DeviceEvent(t.Context(), map[string]any{}) {
				t.Fatal("acknowledged non-2xx")
			}
		})
	}
	for _, raw := range []string{good, "HTTP/1.1 503 Busy\r\nContent-Type: application/json\r\nContent-Length: 2\r\n\r\n{}", "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 1\r\n\r\n{", "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 16385\r\n\r\n"} {
		t.Run(raw[:12], func(t *testing.T) {
			f.answer(raw)
			if _, err := f.Describe(t.Context(), "colab"); err == nil {
				t.Fatal("accepted invalid description")
			}
		})
	}
	if _, err := f.Describe(t.Context(), "-"); err == nil {
		t.Fatal("reserved shell became an extension")
	}
}

type owner struct {
	state *session.State
	ctx   session.DeviceContext
}

func (o owner) ContextFor(_ context.Context, cookie, requested *string) (session.Admitted, bool) {
	if o.state.Ended() || cookie == nil || *cookie != "tmt_door=owner" || requested != nil {
		return session.Admitted{}, false
	}
	return session.Admitted{Context: o.ctx, Session: o.state}, true
}
func TestShellRechecksOwnerAfterSnapshot(t *testing.T) {
	for _, kind := range []string{"missing", "invalid", "cross-site", "revoked", "method", "upgrade", "body", "trailing slash"} {
		t.Run(kind, func(t *testing.T) {
			o := owner{state: session.NewState(time.Now)}
			calls := 0
			f := setup(t, Config{Sessions: o, Shell: func(context.Context, session.Admitted) ([]byte, error) {
				calls++
				o.state.End()
				return []byte(`{"private":true}`), nil
			}})
			r := request("GET", prefix+"/x/-/shell", "")
			r.Header.Set("Cookie", "tmt_door=owner")
			status := 404
			want := 0
			switch kind {
			case "missing":
				r.Header.Del("Cookie")
			case "invalid":
				r.Header.Set("Cookie", "tmt_door=other")
			case "cross-site":
				r.Header.Set("Sec-Fetch-Site", "cross-site")
				status = 403
			case "revoked":
				want = 1
			case "method":
				r.Method = "POST"
			case "upgrade":
				r = ws(prefix + "/x/-/shell")
			case "body":
				r.ContentLength = 1
			case "trailing slash":
				r = request("GET", prefix+"/x/-/shell/", "")
			}
			f.deny(r, status)
			if calls != want || len(f.requests) > 0 {
				t.Fatal("unexpected snapshot or forwarding", calls)
			}
		})
	}
}
func TestTransportAttachAndCapacityShareEndFence(t *testing.T) {
	for range 100 {
		state := session.NewState(time.Now)
		start := make(chan struct{})
		result := make(chan bool, 1)
		go func() { <-start; result <- state.EndIfDetached() }()
		close(start)
		release, attached := state.Attach()
		ended := <-result
		if attached == ended || state.HasTransport() != attached {
			t.Fatal("both end and attach won or neither did")
		}
		if attached {
			release()
			if !state.EndIfDetached() {
				t.Fatal("detached state stayed busy")
			}
		}
	}
}
func TestUnresponsiveCallbackAndPublicDeadlinesCloseSocket(t *testing.T) {
	for _, kind := range []string{"event", "describe", "public", "stop"} {
		t.Run(kind, func(t *testing.T) {
			f := setup(t, Config{})
			closed := make(chan error, 1)
			f.respond(func(c net.Conn, _ *http.Request) { var b [1]byte; _, err := c.Read(b[:]); closed <- err })
			ctx, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
			defer cancel()
			switch kind {
			case "event":
				if f.DeviceEvent(ctx, map[string]any{}) {
					t.Fatal("unacknowledged event")
				}
			case "describe":
				if _, err := f.Describe(ctx, "colab"); err == nil {
					t.Fatal("unanswered description")
				}
			case "public":
				f.deny(request("GET", "/read/abcd", "").WithContext(ctx), 502)
			case "stop":
				result := make(chan int, 1)
				go func() { result <- f.call(request("GET", base, "")).Code }()
				f.seen()
				f.Shutdown()
				if code := <-result; code != 502 {
					t.Fatal(code)
				}
			}
			select {
			case err := <-closed:
				if err != io.EOF {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("held extension connection")
			}
		})
	}
}
