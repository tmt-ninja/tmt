package remotecmd

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/door"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/operations"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
	"github.com/tmt-ninja/tmt/go/test/serveproxy"
)

const tailnetName = "desk.tail-example.ts.net"

// tailnetSite opens Colab's mount on the network door for this test only. A
// shipped door refuses it twice: serve does not start beside a mounted Colab,
// and Site.Admit has no mount route in network mode. The mount also takes an
// https origin for its host, so the test hands it that value.
type tailnetSite struct {
	*door.Site
	origin string
}

func (s tailnetSite) mounted(r *http.Request) (*http.Request, bool) {
	if !strings.HasPrefix(r.RequestURI, s.Mounts.Base()+"colab/") {
		return r, false
	}
	inner := r.WithContext(r.Context())
	inner.Host = s.origin
	return inner, true
}

func (s tailnetSite) Admit(r *http.Request) (int, *door.Reply) {
	inner, ok := s.mounted(r)
	if !ok {
		return s.Site.Admit(r)
	}
	limit, status := s.Mounts.Admit(inner)
	if status != 0 {
		return 0, door.Empty(status)
	}
	return limit, nil
}

func (s tailnetSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if inner, ok := s.mounted(r); ok {
		s.Mounts.ServeHTTP(w, inner)
		return
	}
	s.Site.ServeHTTP(w, r)
}

type tailnetDoor struct {
	store   *remotestore.Store
	devices *operations.Devices
	prefix  string
	window  string
}

// tailnetWorld is one machine: its state, a Colab stand-in and the proxy,
// which keeps running while doors come and go behind it.
type tailnetWorld struct {
	t       *testing.T
	root    string
	backend string
	proxy   *serveproxy.Proxy
}

func newTailnetWorld(t *testing.T) *tailnetWorld {
	t.Helper()
	// Unix socket paths are short; t.TempDir is too long on macOS.
	root, err := os.MkdirTemp("/tmp", "tmt-net-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(root); err != nil {
			t.Error(err)
		}
	})
	if err := os.Mkdir(filepath.Join(root, "colab"), 0700); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(root, "colab", "door.sock")
	colab, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(socket, 0600); err != nil {
		t.Fatal(err)
	}
	var serving sync.WaitGroup
	serving.Go(func() { serveColabStandIn(colab, &serving) })
	t.Cleanup(func() {
		colab.Close()
		serving.Wait()
	})
	free, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	backend := free.Addr().String()
	if err := free.Close(); err != nil {
		t.Fatal(err)
	}
	proxy, err := serveproxy.Start(tailnetName, backend)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := proxy.Close(); err != nil {
			t.Error(err)
		}
	})
	return &tailnetWorld{t: t, root: root, backend: backend, proxy: proxy}
}

// serveColabStandIn answers with the head it received, or echoes a tunnel.
func serveColabStandIn(l net.Listener, serving *sync.WaitGroup) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		serving.Go(func() {
			defer c.Close()
			reader := bufio.NewReader(c)
			var head strings.Builder
			for {
				line, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				if line == "\r\n" {
					break
				}
				head.WriteString(line)
			}
			if strings.Contains(strings.ToLower(head.String()), "upgrade: websocket") {
				io.WriteString(c, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n\r\n")
				io.Copy(c, reader)
				return
			}
			fmt.Fprintf(c, "HTTP/1.1 200 OK\r\nContent-Type: text/plain\r\nContent-Length: %d\r\n\r\n%s", head.Len(), head.String())
		})
	}
}

// door runs one real network door on the machine's fixed loopback port.
func (w *tailnetWorld) door(run func(tailnetDoor)) {
	w.t.Helper()
	ctx := w.t.Context()
	admission, err := door.Admit(w.root)
	if err != nil {
		w.t.Fatal(err)
	}
	err = remotestore.WithDoor(ctx, w.root, nil, func(store *remotestore.Store, key remotestore.MachineKey, _ *os.File) error {
		m, err := store.Machine(ctx)
		if err != nil {
			return err
		}
		origin := w.proxy.Origin()
		listener, err := admission.Network(door.NetworkBinding{Listen: w.backend, PublicOrigin: origin, TLS: "proxy", ProxyPeers: "127.0.0.1/32"})
		if err != nil {
			return err
		}
		if err := store.BindOrigin(ctx, origin, false); err != nil {
			listener.Close()
			return err
		}
		window := remoteprotocol.NewID()
		sessions := session.New(session.Config{MachineID: m.ID, WindowID: window, DoorOrigin: origin, CookiePath: m.RoutePrefix + "/x/", Key: key, Store: store, Idle: session.Idle})
		routes, err := door.NewRoutes(4096, m.RoutePrefix)
		if err != nil {
			listener.Close()
			return err
		}
		routes.WithSessions(sessions).WithInvites(&pairing.Invites{Store: store, Machine: m.ID, Window: window, Origin: origin, Prefix: m.RoutePrefix, Key: key.Public(), EndDevice: sessions.EndDevice})
		site := door.NewSite(routes, mount.Config{Root: w.root, Origin: origin, Prefix: m.RoutePrefix, Sessions: sessions}, door.NewPages(origin, m.ID, window, m.RoutePrefix))
		serving, stop := context.WithCancel(ctx)
		ended := make(chan error, 1)
		go func() { ended <- listener.Run(serving, tailnetSite{site, origin}) }()
		// A failed assertion leaves run through Goexit; the door still ends first.
		defer func() {
			stop()
			if err := <-ended; err != nil {
				w.t.Error("door:", err)
			}
		}()
		run(tailnetDoor{store: store, devices: operations.NewDevices(sessions, nil), prefix: m.RoutePrefix, window: window})
		return nil
	})
	if err != nil {
		w.t.Fatal(err)
	}
}

// cookieJar keeps the door cookie, which the command line client ignores.
type cookieJar struct {
	http.RoundTripper
	set string
}

func (j *cookieJar) RoundTrip(r *http.Request) (*http.Response, error) {
	res, err := j.RoundTripper.RoundTrip(r)
	if err == nil && res.Header.Get("Set-Cookie") != "" {
		j.set = res.Header.Get("Set-Cookie")
	}
	return res, err
}

// enrol pairs one device through the proxy with a one-time invitation.
func (w *tailnetWorld) enrol(d tailnetDoor, jar *cookieJar) *deviceKey {
	w.t.Helper()
	ctx, origin := w.t.Context(), w.proxy.Origin()
	owner, err := d.store.Invite(ctx, origin, nil, remotestore.InviteRequest{Name: "Pat", Role: "owner"})
	if err != nil {
		w.t.Fatal(err)
	}
	invite, err := d.store.Invite(ctx, origin, nil, remotestore.InviteRequest{Name: "Tablet", Owner: owner.Member})
	if err != nil {
		w.t.Fatal(err)
	}
	log, err := os.CreateTemp(w.t.TempDir(), "login")
	if err != nil {
		w.t.Fatal(err)
	}
	defer log.Close()
	var file deviceFile
	save := func(raw []byte) error { return json.Unmarshal(raw, &file) }
	if err := login(ctx, nil, save, origin+d.prefix, invite.Secret, log, log, jar); err != nil || file.Current == nil {
		w.t.Fatal("pair through the proxy:", err)
	}
	file.Current.transport = jar
	return file.Current
}

type tailnetReply struct {
	status int
	header http.Header
	body   string
}

func (w *tailnetWorld) send(method, path, host string, fields map[string]string) tailnetReply {
	w.t.Helper()
	transport := w.proxy.Transport()
	defer transport.CloseIdleConnections()
	var body io.Reader
	if method == "POST" {
		body = strings.NewReader("{}")
	}
	r, err := http.NewRequestWithContext(w.t.Context(), method, w.proxy.Origin()+path, body)
	if err != nil {
		w.t.Fatal(err)
	}
	r.Host = host
	if method == "POST" {
		r.Header.Set("Content-Type", "application/json")
	}
	for name, value := range fields {
		// Assigned, not Set: an underscore variant must reach the proxy.
		r.Header[name] = []string{value}
	}
	res, err := transport.RoundTrip(r)
	if err != nil {
		w.t.Fatal(err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(res.Body)
	if err != nil {
		w.t.Fatal(err)
	}
	for name := range res.Header {
		if strings.HasPrefix(name, "Access-Control-") {
			w.t.Fatal("cross-origin API exposed:", name)
		}
	}
	return tailnetReply{res.StatusCode, res.Header, string(raw)}
}

func (w *tailnetWorld) tunnel(d tailnetDoor, cookie, id string) net.Conn {
	w.t.Helper()
	c, err := w.proxy.Dial(w.t.Context())
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { c.Close() })
	if err := c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		w.t.Fatal(err)
	}
	fmt.Fprintf(c, "GET %s/x/colab/live?tmt-session=%s HTTP/1.1\r\nHost: %s\r\nOrigin: %s\r\nCookie: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\nSec-WebSocket-Version: 13\r\n\r\n", d.prefix, id, w.proxy.Name, w.proxy.Origin(), cookie)
	// One byte at a time: nothing after the head may stay in a buffer.
	var head []byte
	for !bytes.HasSuffix(head, []byte("\r\n\r\n")) {
		var b [1]byte
		if _, err := io.ReadFull(c, b[:]); err != nil {
			w.t.Fatalf("upgrade: %v after %q", err, head)
		}
		head = append(head, b[0])
	}
	if !bytes.HasPrefix(head, []byte("HTTP/1.1 101 ")) {
		w.t.Fatalf("upgrade: %q", head)
	}
	return c
}

func echo(t *testing.T, c net.Conn, text string) {
	t.Helper()
	if err := c.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	got := make([]byte, len(text))
	if _, err := io.WriteString(c, text); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(c, got); err != nil || string(got) != text {
		t.Fatalf("echo %q: %v", got, err)
	}
}

// The door must keep every rule when `tailscale serve` stands before it.
func TestDoorBehindTailnetProxy(t *testing.T) {
	w := newTailnetWorld(t)
	origin := w.proxy.Origin()
	jar := &cookieJar{RoundTripper: w.proxy.Transport()}
	var device *deviceKey
	var window string

	if got := w.send("GET", "/", w.proxy.Name, nil); got.status != 502 {
		t.Fatalf("no door yet = %d", got.status)
	}
	w.door(func(d tailnetDoor) {
		window = d.window
		join := d.prefix + "/join"
		plain := w.send("GET", join, w.proxy.Name, nil)
		if plain.status != 200 || !strings.Contains(plain.body, "Pair this browser") {
			t.Fatalf("join = %d %.80q", plain.status, plain.body)
		}
		for _, host := range []string{"other.tail-example.ts.net", "127.0.0.1", w.backend, tailnetName + ":443", tailnetName + "."} {
			if got := w.send("GET", join, host, map[string]string{"X-Forwarded-Host": tailnetName}); got.status != 400 {
				t.Errorf("host %s = %d", host, got.status)
			}
		}
		for _, site := range []string{"https://other.tail-example.ts.net", "http://" + tailnetName, origin + ":8443", "http://" + w.backend, "null", ""} {
			fields := map[string]string{"Origin": site}
			if site == "" {
				fields = nil
			}
			if got := w.send("POST", d.prefix+"/pair", w.proxy.Name, fields); got.status != 403 {
				t.Errorf("origin %q = %d", site, got.status)
			}
		}

		device = w.enrol(d, jar)
		id, err := device.open(t.Context())
		if err != nil {
			t.Fatal("open:", err)
		}
		cookie, attributes, _ := strings.Cut(jar.set, "; ")
		if attributes != "Path="+d.prefix+"/x/; HttpOnly; SameSite=Strict; Secure" {
			t.Fatalf("cookie attributes = %q", attributes)
		}

		forged := map[string]string{"Forwarded": "host=127.0.0.1;proto=http", "X-Forwarded-Host": "127.0.0.1", "X-Forwarded-Proto": "http", "X-Forwarded-For": "127.0.0.1",
			"Tailscale-User-Login": "admin@example.com", "Tailscale_User_Login": "admin@example.com", "Tailscale-Funnel-Request": "?1"}
		if got := w.send("GET", join, w.proxy.Name, forged); got.status != plain.status || got.body != plain.body {
			t.Errorf("forged headers changed the page: %d", got.status)
		}
		shell := d.prefix + "/x/-/shell"
		stranger := w.send("GET", shell, w.proxy.Name, nil)
		if stranger.status == 200 {
			t.Fatal("the proxy's identity headers opened a session")
		}
		if got := w.send("GET", shell, w.proxy.Name, forged); got.status != stranger.status || got.body != stranger.body {
			t.Errorf("forged headers without a session = %d %q, plain %d %q", got.status, got.body, stranger.status, stranger.body)
		}
		page := d.prefix + "/x/colab/page"
		seen := w.send("GET", page, w.proxy.Name, map[string]string{"Cookie": cookie})
		if seen.status != 200 || !strings.Contains(seen.body, "tmt-device-context: ") {
			t.Fatalf("mount = %d %q", seen.status, seen.body)
		}
		if head := strings.ToLower(seen.body); strings.Contains(head, "tailscale") || strings.Contains(head, "forwarded") || strings.Contains(head, serveproxy.Login) || strings.Contains(head, "cookie") {
			t.Errorf("Colab received a proxy header or the cookie: %q", seen.body)
		}
		withForged := map[string]string{"Cookie": cookie}
		for name, value := range forged {
			withForged[name] = value
		}
		if got := w.send("GET", page, w.proxy.Name, withForged); got.status != 200 || got.body != seen.body {
			t.Errorf("forged headers changed what Colab sees: %d %q", got.status, got.body)
		}

		live := w.tunnel(d, cookie, id)
		echo(t, live, "first")
		// Longer than every request deadline of the door and the mount (15 s).
		time.Sleep(17 * time.Second)
		echo(t, live, "after idle")

		target, err := d.store.ResolveMachine(t.Context(), device.Client)
		if err != nil {
			t.Fatal(err)
		}
		if err := live.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		began := time.Now()
		if _, err := d.devices.Terminal(t.Context(), func(s *remotestore.Store) (remotestore.Change, error) {
			return s.TerminalMachine(t.Context(), target, "remove", "", origin)
		}); err != nil {
			t.Fatal("revoke:", err)
		}
		if n, err := live.Read(make([]byte, 1)); n != 0 || err == nil || os.IsTimeout(err) {
			t.Fatalf("socket after revoke: %d %v", n, err)
		}
		if took := time.Since(began); took > time.Second {
			t.Errorf("the socket closed %s after the revoke", took)
		}
		if got := w.send("GET", page, w.proxy.Name, map[string]string{"Cookie": cookie}); strings.Contains(got.body, "tmt-device-context: ") {
			t.Error("a revoked device still has a context")
		}
		if _, err := device.open(t.Context()); err == nil {
			t.Error("a revoked device opened a session")
		}
		device = w.enrol(d, jar)
	})

	if got := w.send("GET", "/", w.proxy.Name, nil); got.status != 502 {
		t.Fatalf("stopped door = %d", got.status)
	}
	if _, err := device.open(t.Context()); err == nil {
		t.Fatal("opened a session without a door")
	}
	w.door(func(d tailnetDoor) {
		if d.window == window {
			t.Fatal("the window did not change")
		}
		id, err := device.open(t.Context())
		if err != nil {
			t.Fatal("open after the restart:", err)
		}
		cookie, _, _ := strings.Cut(jar.set, ";")
		echo(t, w.tunnel(d, cookie, id), "again")
	})
}
