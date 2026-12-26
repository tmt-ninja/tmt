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
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

func pairedOwner() owner {
	return owner{session.NewState(time.Now), session.DeviceContext{DeviceID: remoteprotocol.NewID(), Name: "Laptop é\"\n", Kind: "browser", Origin: origin, GrantRevision: 1, PublicKey: [32]byte{1}}}
}
func forged(r *http.Request) {
	for _, key := range []string{"Tmt-Mount", "Tmt-Device-Context", "Tmt-Origin", "Tmt-Device-Event", "Tmt-Describe", "Tmt-Describe-Features", "Tmt-Object-Proof", "Authorization", "X-Forwarded-For"} {
		r.Header.Set(key, "forged")
	}
}
func assertClean(t *testing.T, r *http.Request) {
	t.Helper()
	if r.Host != strings.TrimPrefix(origin, "http://") || r.Header.Get("Tmt-Mount") != base || r.Header.Get("Cookie") != "" || strings.Contains(fmt.Sprint(r.Header), "forged") {
		t.Fatal(r.Host, r.Header)
	}
}
func TestOwnerAndGuestForwardOnlyAdmittedFields(t *testing.T) {
	o := pairedOwner()
	f := setup(t, Config{Sessions: o})
	for _, cookie := range []string{"", "tmt_door=owner", "tmt_door=stale"} {
		r := request("POST", base+"api", origin)
		forged(r)
		r.Header.Set("Cookie", cookie)
		r.Header.Set("Content-Type", "application/json")
		payload := []byte(`{"x":1}`)
		r.ContentLength = int64(len(payload))
		r.Body = io.NopCloser(bytes.NewReader(payload))
		got := f.call(r)
		if got.Code != 200 || got.Body.String() != "hello" {
			t.Fatal(got)
		}
		seen := f.seen()
		assertClean(t, seen)
		want := ""
		if cookie == "tmt_door=owner" {
			want = o.ctx.HeaderValue()
		}
		body, err := io.ReadAll(seen.Body)
		if err != nil || !bytes.Equal(payload, body) || seen.URL.Path != "/api" || seen.Header.Get("Origin") != origin || seen.Header.Get("Tmt-Device-Context") != want || seen.Header.Get("Tmt-Origin") != "" {
			t.Fatal(seen, string(body), err)
		}
	}
}
func TestForwardPreservesRefusalBeforeBodyRead(t *testing.T) {
	f := setup(t, Config{})
	f.respondOnHead(func(c net.Conn, r *http.Request) {
		if r.Method != "POST" || r.RequestURI != "/api/management" || r.ContentLength != maxBody {
			t.Error("unexpected request", r)
			return
		}
		if _, err := io.WriteString(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 6\r\n\r\ndenied"); err != nil {
			t.Error(err)
		}
	})
	conn, err := net.DialTimeout("unix", f.socket, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Keep the body larger than the socket queue even after header read-ahead.
	if err := conn.(*net.UnixConn).SetWriteBuffer(4096); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	r := request("POST", base+"api/management", origin)
	reply, err := f.forward(conn, r, route{rest: "/api/management"}, make([]byte, maxBody), nil, "")
	if err != nil {
		t.Fatal(err)
	}
	got := httptest.NewRecorder()
	relayHTTP(ctx, got, reply, false)
	if got.Code != 403 || got.Body.String() != "denied" {
		t.Fatal(got.Code, got.Body.String())
	}
}

func TestPublicReaderExactPathAndResponsePolicy(t *testing.T) {
	f := setup(t, Config{Sessions: noLookup{}})
	for _, id := range []string{"aB_0", strings.Repeat("Z9_-", 16)} {
		for _, policy := range []string{"unsafe-url", "origin", "same-origin", "no-referrer"} {
			for _, public := range []bool{true, false} {
				target := base + id
				if public {
					target = "/read/" + id
				}
				r := request("GET", target, origin)
				r.Header.Set("Cookie", "tmt_door=owner")
				forged(r)
				f.answer("HTTP/1.1 200 OK\r\nContent-Length: 2\r\nSet-Cookie: evil=1\r\nSet-Cookie: bad=2\r\nReferrer-Policy: " + policy + "\r\nCache-Control: public\r\nContent-Security-Policy: default-src 'self'\r\n\r\nok")
				if !public {
					r.Header.Del("Cookie")
				}
				got := f.call(r)
				seen := f.seen()
				assertClean(t, seen)
				want := "/" + id
				cache := "public"
				if public {
					want = target
					cache = "no-store"
				}
				ref := "no-referrer"
				if policy == "same-origin" {
					ref = policy
				}
				h := got.Header()
				if got.Code != 200 || seen.RequestURI != want || seen.Header.Get("Tmt-Device-Context") != "" || h.Get("Set-Cookie") != "" || h.Get("Cache-Control") != cache || h.Get("Referrer-Policy") != ref || h.Get("Content-Security-Policy") != "default-src 'self'" || h.Get("X-Content-Type-Options") != "nosniff" {
					t.Fatal(got, seen)
				}
			}
		}
	}
}
func TestStreamsExactLargeAndTruncatedBodies(t *testing.T) {
	f := setup(t, Config{})
	body := bytes.Repeat([]byte{0, 1, 2, 255}, 1<<20)
	f.respond(func(c net.Conn, _ *http.Request) {
		fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n", len(body))
		c.Write(body)
	})
	got := f.call(request("GET", base, ""))
	if got.Code != 200 || !bytes.Equal(body, got.Body.Bytes()) {
		t.Fatal(got.Code, got.Body.Len())
	}
	f.answer("HTTP/1.1 200 OK\r\nContent-Length: 9\r\n\r\nshort")
	got = f.call(request("GET", base, ""))
	if got.Header().Get("Content-Length") != "9" || got.Body.String() != "short" {
		t.Fatal(got)
	}
	for _, status := range []int{204, 304} {
		f.answer(fmt.Sprintf("HTTP/1.1 %d Response\r\n\r\n", status))
		if r := f.call(request("GET", base, "")); r.Code != status || r.Body.Len() != 0 {
			t.Fatal(r)
		}
	}
}

func TestPrivateCallbacksAndShellMarkers(t *testing.T) {
	o := pairedOwner()
	var f *fixture
	f = setup(t, Config{Sessions: o, Shell: func(ctx context.Context, _ session.Admitted) ([]byte, error) { return f.Describe(ctx, "colab") }})
	const description = `{"version":1,"rail":{"label":"Colab","icon":"file-text","path":"/","order":100},"menu":[],"settings":[],"needsYou":7}`
	f.answer(fmt.Sprintf("HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", len(description), description))
	r := request("GET", prefix+"/x/-/shell", "")
	r.Header.Set("Cookie", "tmt_door=owner")
	got := f.call(r)
	if got.Code != 200 || got.Body.String() != description {
		t.Fatal(got)
	}
	seen := f.seen()
	assertClean(t, seen)
	if seen.RequestURI != "/.tmt/remote/describe" || seen.Header.Get("Tmt-Describe") != "1" || seen.Header.Get("Tmt-Describe-Features") != "modules, home, page" || seen.Header.Get("Tmt-Device-Context") != "" {
		t.Fatal(seen)
	}
	for _, code := range []int{200, 204, 299} {
		f.answer(fmt.Sprintf("HTTP/1.1 %d Response\r\n\r\n", code))
		if !f.DeviceEvent(t.Context(), map[string]any{"type": "device.revoked"}) {
			t.Fatal(code)
		}
		seen = f.seen()
		assertClean(t, seen)
		data, _ := io.ReadAll(seen.Body)
		if seen.Method != "POST" || seen.RequestURI != "/.tmt/remote/device-events" || seen.Header.Get("Tmt-Device-Event") != "1" || seen.Header.Get("Tmt-Device-Context") != "" || string(data) != `{"type":"device.revoked"}` {
			t.Fatal(seen, string(data))
		}
	}
	f.respond(func(c net.Conn, _ *http.Request) {
		if err := os.Rename(f.socket, f.socket+".old"); err != nil {
			t.Error(err)
		}
		fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", len(description), description)
	})
	if _, err := f.Describe(t.Context(), "colab"); err == nil {
		t.Fatal("stale socket identity disclosed")
	}
}

func (f *fixture) edge() *httptest.Server {
	s := httptest.NewUnstartedServer(f.Mounts)
	addr := s.Listener.Addr().String()
	f.host = addr
	f.cfg.Origin = "http://" + addr
	s.Start()
	f.t.Cleanup(func() { f.Shutdown(); s.Close() })
	return s
}

func (f *fixture) tunnel(s *httptest.Server, cookie string) (net.Conn, *bufio.Reader, *http.Response) {
	f.t.Helper()
	host := s.Listener.Addr().String()
	c, err := net.DialTimeout("tcp", host, time.Second)
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(3 * time.Second))
	r := ws(base + "live")
	r.Host = host
	r.Header.Set("Origin", s.URL)
	r.Header.Set("Cookie", cookie)
	forged(r)
	r.Header.Set("Sec-WebSocket-Protocol", "colab-v1, colab-v2")
	if err := r.Write(c); err != nil {
		f.t.Fatal(err)
	}
	reader := bufio.NewReader(c)
	res, err := http.ReadResponse(reader, r)
	if err != nil {
		f.t.Fatal(err)
	}
	return c, reader, res
}

type ticket struct {
	established, closed atomic.Bool
	stop                chan func()
	onClose             func()
}

func (t *ticket) BindTransport(close func()) { t.stop <- close }
func (t *ticket) Establish()                 { t.established.Store(true) }
func (t *ticket) Close() {
	t.closed.Store(true)
	if t.onClose != nil {
		t.onClose()
	}
}
func TestUpgradeStripsForgedAuthorityAndKeepsNegotiation(t *testing.T) {
	for _, kind := range []string{"owner", "guest", "no channel"} {
		t.Run(kind, func(t *testing.T) {
			o := pairedOwner()
			id := remoteprotocol.NewID()
			token := &ticket{stop: make(chan func(), 1)}
			f := setup(t, Config{Sessions: o, Prepare: func(_ context.Context, name string, b *session.OwnerBinding) (string, Ticket) {
				if name != "colab" || (b == nil) != (kind == "guest") || b != nil && (b.Session != o.state || b.DeviceID != o.ctx.DeviceID || b.GrantRevision != 1) {
					t.Error("bad owner binding")
				}
				if kind == "no channel" {
					return "", nil
				}
				return id, token
			}})
			f.respond(func(c net.Conn, _ *http.Request) {
				io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nSec-WebSocket-Protocol: colab-v2\r\nSet-Cookie: bad=1\r\n\r\nfirst")
				io.Copy(c, c)
			})
			server := f.edge()
			cookie := "tmt_door=owner"
			if kind == "guest" {
				cookie = ""
			}
			c, reader, reply := f.tunnel(server, cookie)
			if reply.StatusCode != 101 || reply.Header.Get("Sec-WebSocket-Protocol") != "colab-v2" || reply.Header.Get("Set-Cookie") != "" {
				t.Fatal(reply)
			}
			seen := f.seen()
			contextValue := o.ctx.HeaderValue()
			if kind == "guest" {
				contextValue = ""
			}
			if kind == "no channel" {
				id = ""
			}
			if seen.Header.Get("Sec-WebSocket-Protocol") != "colab-v1, colab-v2" || seen.Header.Get("Cookie") != "" || seen.Header.Get("Tmt-Origin") != id || seen.Header.Get("Tmt-Device-Context") != contextValue || strings.Contains(fmt.Sprint(seen.Header), "forged") {
				t.Fatal(seen.Header)
			}
			data := bytes.Repeat([]byte{0, 0xff, 1}, 20000)
			if _, err := c.Write(data); err != nil {
				t.Fatal(err)
			}
			got := make([]byte, len(data)+5)
			if _, err := io.ReadFull(reader, got); err != nil || !bytes.Equal(got, append([]byte("first"), data...)) {
				t.Fatal("tunnel altered bytes", err)
			}
			if kind != "no channel" {
				if !token.established.Load() {
					t.Fatal("missing origin establishment")
				}
				(<-token.stop)()
			} else {
				c.Close()
			}
			f.Shutdown()
			if kind != "no channel" && !token.closed.Load() || o.state.HasTransport() {
				t.Fatal("leaked origin or session")
			}
		})
	}
}

func TestTunnelIdleAndTeardownRetainCapacity(t *testing.T) {
	for _, kind := range []string{"quiet", "buffered", "upstream closes", "client closes"} {
		t.Run(kind, func(t *testing.T) {
			teardown, release := make(chan struct{}), make(chan struct{})
			var prepared atomic.Bool
			f := setup(t, Config{Prepare: func(context.Context, string, *session.OwnerBinding) (string, Ticket) {
				if !prepared.CompareAndSwap(false, true) {
					return "", nil
				}
				return remoteprotocol.NewID(), &ticket{stop: make(chan func(), 1), onClose: func() {
					close(teardown)
					select {
					case <-release:
					case <-time.After(4 * time.Second):
						t.Error("teardown barrier timed out")
					}
				}}
			}})
			f.slots = make(chan struct{}, 1)
			if kind == "quiet" {
				f.idle = 300 * time.Millisecond
			}
			payload := bytes.Repeat([]byte("data"), 10000)
			send := make(chan struct{})
			f.respond(func(c net.Conn, _ *http.Request) {
				io.WriteString(c, upgrade)
				if kind == "buffered" || kind == "upstream closes" {
					select {
					case <-send:
					case <-t.Context().Done():
						return
					}
					if kind == "buffered" {
						c.Write(payload)
					}
					return
				}
				io.Copy(io.Discard, c)
			})
			s := f.edge()
			c, reader, reply := f.tunnel(s, "")
			if reply.StatusCode != 101 {
				t.Fatal(reply)
			}
			f.seen()
			_, _, busy := f.tunnel(s, "")
			if busy.StatusCode != 503 || busy.Header.Get("Retry-After") != "5" || len(f.requests) != 0 {
				t.Fatal("capacity not reserved")
			}
			close(send)
			if kind == "client closes" {
				c.Close()
			} else {
				got, err := io.ReadAll(reader)
				if err != nil || kind == "buffered" && !bytes.Equal(payload, got) {
					t.Fatal(len(got), err)
				}
			}
			select {
			case <-teardown:
			case <-time.After(3 * time.Second):
				t.Fatal("no teardown")
			}
			_, _, busy = f.tunnel(s, "")
			if busy.StatusCode != 503 || len(f.requests) != 0 {
				t.Fatal("premature capacity release")
			}
			close(release)
			f.workers.Wait()
			f.answer(upgrade + "again")
			_, next, reply := f.tunnel(s, "")
			if reply.StatusCode != 101 {
				t.Fatal(reply)
			}
			if got, err := io.ReadAll(next); err != nil || string(got) != "again" {
				t.Fatal(string(got), err)
			}
			f.Shutdown()
			if len(f.slots) != 0 {
				t.Fatal("slot not released")
			}
		})
	}
}

func TestReadBypassesExtensionAndKeepsProofPrivate(t *testing.T) {
	calls := 0
	f := setup(t, Config{ObjectRead: func(w http.ResponseWriter, r *http.Request, name, id string) error {
		calls++
		if name != "colab" || id != "token" || r.Header.Get("Tmt-Object-Proof") != "proof" {
			t.Error("wrong read binding")
		}
		w.WriteHeader(204)
		return nil
	}})
	r := request("GET", base+"objects/read/token", "")
	r.Header.Set("Tmt-Object-Proof", "proof")
	if got := f.call(r); got.Code != 204 || calls != 1 || len(f.requests) != 0 {
		t.Fatal(got)
	}
	f.deny(request("POST", base+"objects/read/token", origin), 404)
	f.deny(ws(base+"objects/read/token"), 404)
	if calls != 1 {
		t.Fatal("forged proof consumed")
	}
}

func TestDesignMountKeepsExtensionOwnerPolicy(t *testing.T) {
	f := setup(t, Config{Sessions: pairedOwner()})
	f.respond(func(c net.Conn, r *http.Request) {
		if r.Header.Get("Tmt-Device-Context") == "" {
			io.WriteString(c, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n")
			return
		}
		io.WriteString(c, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\nContent-Security-Policy: default-src 'self'\r\nSet-Cookie: bad=1\r\n\r\n")
	})
	for _, cookie := range []string{"tmt_door=owner", "tmt_door=other"} {
		r := request("GET", base+"design/library", "")
		r.Header.Set("Cookie", cookie)
		got := f.call(r)
		if f.seen().URL.Path != "/design/library" || got.Header().Get("Set-Cookie") != "" {
			t.Fatal("bad projection")
		}
		if cookie == "tmt_door=owner" {
			if got.Code != 200 || got.Header().Get("Content-Security-Policy") != "default-src 'self'" {
				t.Fatal(got)
			}
		} else if got.Code != 403 {
			t.Fatal(got)
		}
	}
}
func TestPageMappingRejectsUnknownOrMalformedFamilies(t *testing.T) {
	f := setup(t, Config{})
	for _, target := range []string{"/page/foo.bar", "/page//", "/page/" + strings.Repeat("a", 161), "/colab/foo.bar", "/colab//", "/colab/" + strings.Repeat("a", 161), "/studio/", "/read/xx", prefix + "/x/-/shell"} {
		if _, _, ok := f.ExtensionOf(target); ok {
			t.Fatal(target)
		}
	}
	for _, target := range []string{"/page", "/page/", "/page/a_b/2-x?x", "/colab", "/colab/", "/colab/a_b/2-x?x", "/read/abcd", base + "design/library"} {
		if name, path, ok := f.ExtensionOf(target); !ok || name != "colab" || path != base {
			t.Fatal(target)
		}
	}
}
