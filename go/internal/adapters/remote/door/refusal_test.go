package door

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const prefix = "/r/k7qxm4tz2pbwn6rh"

func fixture(t *testing.T) (*Door, *Site) {
	t.Helper()
	d, err := bindLoopback(0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.listener.Close() })
	routes, err := NewRoutes(1024, prefix)
	if err != nil {
		t.Fatal(err)
	}
	site := NewSite(routes, mount.Config{Root: t.TempDir(), Origin: d.Origin, Prefix: prefix}, NewPages(d.Origin, "machine", "window", prefix))
	return d, site
}
func start(t *testing.T, d *Door, s Handler) context.CancelFunc {
	t.Helper()
	cancel, _ := startWithShutdown(t, d, s)
	return cancel
}

func startWithShutdown(t *testing.T, d *Door, s Handler) (context.CancelFunc, <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		runErr = d.Run(ctx, s)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
			if runErr != nil {
				t.Error(runErr)
			}
		case <-time.After(5 * time.Second):
			t.Error("shutdown stuck")
		}
	})
	return cancel, done
}

func connect(t *testing.T, d *Door) *net.TCPConn {
	t.Helper()
	c, err := net.DialTimeout("tcp4", d.host, time.Second*3)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	if err := c.SetDeadline(time.Now().Add(8 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return c.(*net.TCPConn)
}
func exchange(t *testing.T, d *Door, req string, status int) string {
	t.Helper()
	c := connect(t, d)
	defer c.Close()
	if _, err := io.WriteString(c, req); err != nil {
		t.Fatal(err)
	}
	c.CloseWrite()
	data, err := io.ReadAll(c)
	if err != nil || !strings.HasPrefix(string(data), fmt.Sprintf("HTTP/1.1 %d ", status)) {
		t.Fatalf("%.100q: want %d, got %.160q %v", req, status, data, err)
	}
	return string(data)
}
func request(d *Door, method, path, fields, body string) string {
	return fmt.Sprintf("%s %s HTTP/1.1\r\nHost: %s\r\n%sContent-Length: %d\r\n\r\n%s", method, path, d.host, fields, len(body), body)
}

const jsonType = "Content-Type: application/json\r\n"

func TestExactNumericHostRefusesRebinding(t *testing.T) {
	d, s := fixture(t)
	start(t, d, s)
	valid := request(d, "POST", prefix+"/append", jsonType, "{}")
	exchange(t, d, valid, 404)
	exchange(t, d, strings.Replace(valid, "Host: "+d.host+"\r\n", "", 1), 400)
	port := d.Addr().Port
	data, err := os.ReadFile("../../../../../contracts/colab-origins-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Outside []string `json:"outsideOrigins"`
	}
	if err := json.Unmarshal(data, &vectors); err != nil || len(vectors.Outside) < 5 {
		t.Fatal(err)
	}
	hosts := []string{"127.0.0.1", fmt.Sprint("attacker.invalid:", port), fmt.Sprint("127.0.0.1.evil:", port), d.host + "\r\nHost: " + d.host}
	for _, v := range vectors.Outside {
		_, h, _ := strings.Cut(v, "://")
		h = strings.NewReplacer("<port>", fmt.Sprint(port), "<otherPort>", fmt.Sprint(port%65535+1)).Replace(h)
		if h != d.host {
			hosts = append(hosts, h)
		}
	}
	for _, h := range hosts {
		t.Run(h, func(t *testing.T) { exchange(t, d, strings.Replace(valid, d.host, h, 1), 400) })
	}
}
func TestBindingFramingRefusals(t *testing.T) {
	d, s := fixture(t)
	s.Pages = nil
	start(t, d, s)
	valid := request(d, "POST", prefix+"/append", jsonType, "{}")
	for _, field := range []string{"Transfer-Encoding: chunked", "Content-Length: 2", "Cookie: sid=x", "Authorization: x", "Forwarded: host=x", "X-Forwarded-Host: x", "X-Forwarded-Proto: https", "Origin: cli\r\nOrigin: null", " Content-Type: x", "X-Invalid: a\x00b"} {
		t.Run(field, func(t *testing.T) {
			exchange(t, d, request(d, "POST", prefix+"/append", field+"\r\n"+jsonType, "{}"), 400)
		})
	}
	for _, row := range []struct {
		old, new string
		status   int
	}{
		{"Content-Length: 2", "Content-Length: 02", 400}, {"Content-Length: 2\r\n", "", 400}, {"Content-Length: 2", "Content-Length: 999999999", 413}, {"application/json", "text/plain", 400},
		{"/append", "/append?x=1", 400}, {"/append", "/%61ppend", 400}, {"/append", "/./append", 400}, {"/append", "//append", 400}, {"POST", "GET", 404}, {prefix, "/r/aaaaaaaaaaaaaaaa", 404}, {"\r\nHost", "\nHost", 400}, {"Host:", "Connection: Upgrade\r\nUpgrade: websocket\r\nHost:", 404}, {"HTTP/1.1", "HTTP/1.0", 400}, {prefix, "http://other", 400}, {"{}", "{}x", 400}, {"{}", "{", 400},
	} {
		t.Run(row.new, func(t *testing.T) { exchange(t, d, strings.Replace(valid, row.old, row.new, 1), row.status) })
	}
	fields := ""
	for i := 0; i < 29; i++ {
		fields += fmt.Sprintf("X-%d: ok\r\n", i)
	}
	exchange(t, d, request(d, "POST", prefix+"/append", fields+jsonType, "{}"), 404)
	exchange(t, d, request(d, "POST", prefix+"/append", fields+"X-A: a\r\n"+jsonType, "{}"), 400)
	exchange(t, d, "GET / HTTP/1.1\r\nX: "+strings.Repeat("x", HeaderBytes), 413)
	exchange(t, d, request(d, "GET", "/", "", ""), 404)
	for _, n := range []int{0, CoreInputBytes + 1} {
		if _, err := NewRoutes(n, prefix); err == nil {
			t.Fatal(n)
		}
	}
	if _, err := NewRoutes(1, "/bad"); err == nil {
		t.Fatal("bad prefix")
	}
	for _, delta := range []int{0, 1} {
		exchange(t, d, request(d, "POST", prefix+"/pair", jsonType, strings.Repeat("x", remoteprotocol.PairBodyBytes+delta)), []int{404, 413}[delta])
	}
}
func TestOriginAndRouteRefusals(t *testing.T) {
	d, s := fixture(t)
	s.Reads = NewReads("/absent")
	s.Diagnostics = &Diagnostics{}
	start(t, d, s)
	for _, path := range []string{"/", "/remote/pair", "/pair?code=secret", "/sdk/pages.css", "/p/abcd", "/read/abcd", prefix + "/x/-/shell", prefix + "/x/-/limits", prefix + "/x/colab/"} {
		t.Run(path, func(t *testing.T) {
			exchange(t, d, request(d, "GET", path, "Origin: https://outside.invalid\r\n", ""), 403)
		})
	}
	for _, p := range []string{"/sdk/mount", prefix + "/x/-/diagnostics"} {
		for _, origin := range []string{"", "Origin: null\r\n"} {
			exchange(t, d, request(d, "POST", p, origin+jsonType, "{}"), 403)
		}
	}
	for _, p := range []string{"/pair", "/read/abcd", prefix + "/x/-/shell", prefix + "/x/-/digest/7d"} {
		exchange(t, d, request(d, "GET", p, "Sec-Fetch-Site: cross-site\r\n", ""), 403)
	}
	for _, p := range []string{"/join", "/join/a", "/pair/abc", "/remote/pair/bad", "/remote/devices", "/remote/people", "/p", "/p/abc", "/p/bad.id", "/read", "/read/abc", "/read/abcd/", "/unknown", "/design", "/sdk/pair-offer", prefix + "/x/-/shell", prefix + "/x/-/limits", prefix + "/x/-/digest/24h", prefix + "/x/-/digest/savings/24h/2m", prefix + "/x/-/diagnostics"} {
		t.Run(p, func(t *testing.T) { exchange(t, d, request(d, "GET", p, "", ""), 404) })
	}
	for _, p := range []string{"/design?q=x", "/sdk/mount?a=b", prefix + "/x/-/limits?a=x"} {
		exchange(t, d, request(d, "GET", p, "", ""), 400)
	}
	origin := "Origin: " + d.Origin + "\r\n"
	for _, b := range []string{"{}", `{"path":null}`, `{"path":42}`, `{"path":"x","extra":1}`, `{"path":"x","path":"y"}`} {
		exchange(t, d, request(d, "POST", "/sdk/mount", origin+jsonType, b), 400)
	}
	exchange(t, d, request(d, "POST", "/sdk/mount", origin, "{}"), 400)
	exchange(t, d, request(d, "POST", "/sdk/mount", origin+jsonType, strings.Repeat("x", 2049)), 413)
	exchange(t, d, request(d, "POST", prefix+"/x/-/diagnostics", origin+jsonType, "[]"), 404)
	for _, path := range []string{"limits", "digest/24h", "digest/savings/7d/10m"} {
		p := prefix + "/x/-/" + path
		for _, method := range []string{"HEAD", "POST", "PUT"} {
			exchange(t, d, request(d, method, p, "", ""), 404)
		}
		exchange(t, d, request(d, "GET", p, "", "x"), 404)
		exchange(t, d, request(d, "GET", p, "Upgrade: websocket\r\n", ""), 404)
	}
}
func TestTargetAndOpaqueQueryRefusals(t *testing.T) {
	for _, p := range []string{"", "r/x", "http://bad/", "/x/../a", "/x/./a", "/x//c", "/x/a#b", "/x\\c", "/p/abcd?", "/p/abcd?a=b#c", "/p/abcd?a=b c", "/p/abcd?a=/../x", "/p/abcd?a=b;c", "/p/abcd?tmt-session=x", "/p/../r/a?q=x", "/p//a?q=x", "/colab?a=b&tmt-session=y", "/home?q=x", "/x/colab/?read=a", "/r/a/x/colab/pages/abcd?open=a", "/colab?%61=x", "/colab?a=%fg", "/colab?a=%", "/colab?a=x&&b=c", "/pair?a=#x", "/x?tmt-session=123"} {
		if Target(p) {
			t.Error(p)
		}
	}
	for _, p := range []string{"/", "/x/colab/", "/p/abcd?q=%23%2F", "/settings?a=b&c=d-e_f.g~h", "/colab/pages/a?read=tmt-session", "/pair?discard=/a", "/x?tmt-session=11111111-1111-4111-8111-111111111111"} {
		if !Target(p) {
			t.Error(p)
		}
	}
}
func TestUnauthenticatedAttemptsAreBounded(t *testing.T) {
	d, s := fixture(t)
	now := time.Now()
	s.Routes.now = func() time.Time { return now }
	for i := 0; i <= AttemptsPerMinute; i++ {
		_, r := s.Routes.Admit(&http.Request{Method: "POST", RequestURI: prefix + "/pair", Header: http.Header{"Content-Type": {"application/json"}, "Content-Length": {"2"}}})
		if i == AttemptsPerMinute {
			if r == nil || r.Status != 429 {
				t.Fatal(r)
			}
		} else if r != nil {
			t.Fatal(i)
		}
	}
	now = now.Add(time.Minute)
	if !s.Routes.attempt(nil) {
		t.Fatal("no reset")
	}
	start(t, d, s)
	exchange(t, d, request(d, "POST", prefix+"/append", jsonType, "{}"), 404)
}

func TestOnePeerCannotUseUpTheAttemptsOfAll(t *testing.T) {
	_, s := fixture(t)
	now := time.Now()
	s.Routes.now = func() time.Time { return now }
	s.Routes.WithPeerLimit()
	from := func(address string) bool { return s.Routes.attempt(&http.Request{RemoteAddr: address}) }
	for i := range 2 * AttemptsPerMinute {
		if got := from(fmt.Sprintf("192.0.2.1:%d", 1000+i)); got != (i < AttemptsPerPeerPerMinute) {
			t.Fatalf("attempt %d of one peer = %v", i+1, got)
		}
	}
	for i := range AttemptsPerPeerPerMinute + 1 {
		if got := from(fmt.Sprintf("[2001:db8::%d]:443", i+1)); got != (i < AttemptsPerPeerPerMinute) {
			t.Fatalf("attempt %d of one IPv6 network = %v", i+1, got)
		}
	}
	if !from("192.0.2.2:1") {
		t.Fatal("another peer was refused")
	}
	for i := range 1000 {
		from(fmt.Sprintf("10.0.%d.%d:1", i/250, i%250))
	}
	if len(s.Routes.peers) > AttemptsPerMinute || from("192.0.2.3:1") {
		t.Fatal("the bound of all peers is gone", len(s.Routes.peers))
	}
	now = now.Add(time.Minute)
	if !from("192.0.2.1:1") {
		t.Fatal("no reset")
	}
}

func TestOpenRefusesPrivateAndMalformedTargets(t *testing.T) {
	for _, p := range []string{"https://evil/", "//evil", "/pair", "/remote/pair", "/read/abc", "/p/abcd?q=x", "/colab?tmt-session=id", prefix + "/x/colab/"} {
		if ValidOpen(p) {
			t.Error(p)
		}
	}
}
func TestDiagnosticsRejectsOutsideSchema(t *testing.T) {
	var d Diagnostics
	for _, b := range []string{"null", "[]", `[{"event":"failure","atMs":1,"cause":"access","recovery":"retry"}]`, `[{"event":"phase","phase":"auth","atMs":90000000,"elapsedMs":86400001}]`, `[{"event":"drop","atMs":90000000,"side":"client","category":"close-event","visibility":"visible"}]`, `[{"event":"drop","atMs":90000000,"side":"unknown","category":"close-event","visibility":"hidden","code":5000}]`, `[{"event":"failure","atMs":90000000,"cause":"gone","recovery":"retry","url":"secret"}]`} {
		if d.report([]byte(b), 90000000) {
			t.Error(b)
		}
	}
}

const goodDescription = `{"version":1,"rail":{"path":"/","order":3,"label":"Docs","icon":"house"},"menu":[{"id":"home","label":"Home","path":"/home"}],"settings":[]}`

func TestShellRefusesUntrustedDescription(t *testing.T) {
	for _, r := range [][2]string{{"1,", "1.0,"}, {"3,", "1000,"}, {"Docs", ""}, {"Docs", "a\u202eb"}, {"Docs", strings.Repeat("a", 17)}, {"house", "UPPER"}, {"home", "bad id"}, {"/home", "//other"}, {"/home", "/../escape"}, {"/home", "/p?secret"}, {"[]", "null"}, {"[]", `[],"unknown":true`}, {"[]", `[],"needsYou":10000`}, {"[]", `[],"homePage":"http://other"`}} {
		t.Run(r[1], func(t *testing.T) {
			if _, ok := description([]byte(strings.Replace(goodDescription, r[0], r[1], 1))); ok {
				t.Error(r)
			}
		})
	}
}
func TestClosedReadVocabulary(t *testing.T) {
	data, err := os.ReadFile("../../../../../contracts/owner-reads-v1.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		NotRoutes []string `json:"notRoutes"`
	}
	if err := json.Unmarshal(data, &v); err != nil || len(v.NotRoutes) == 0 {
		t.Fatal(err)
	}
	for _, p := range v.NotRoutes {
		if _, ok := parseRead(p); ok {
			t.Error(p)
		}
	}
}
