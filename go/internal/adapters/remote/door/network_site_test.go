package door

import (
	"context"
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/mount"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/pairing"
	"github.com/tmt-ninja/tmt/go/internal/adapters/remote/session"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

const deskOrigin = "https://desk.example"

type deskBrowser struct{ device session.DeviceContext }

func (d deskBrowser) ContextFor(_ context.Context, cookie, _ *string) (session.Admitted, bool) {
	if cookie == nil || *cookie != "tmt_door=owner" {
		return session.Admitted{}, false
	}
	return session.Admitted{Session: &session.State{}, Context: d.device}, true
}

// With the owner's mount on, a network entry adds the pages and the mount of
// Colab, and nothing else of the web app.
func TestNetworkEntryRoutesColabForTheOwnerOnly(t *testing.T) {
	confirmed := session.DeviceContext{DeviceID: remoteprotocol.NewID(), Kind: "browser", Origin: deskOrigin, Name: "Laptop",
		GrantRevision: 1, MemberID: remoteprotocol.NewID(), MemberRole: "owner", MemberKind: "person", Confirmed: true}
	other := confirmed
	other.Confirmed = false
	root := t.TempDir()
	site := func(on bool, d session.DeviceContext) *Site {
		routes, err := NewRoutes(1024, prefix)
		if err != nil {
			t.Fatal(err)
		}
		routes.WithInvites(&pairing.Invites{Origin: deskOrigin, Prefix: prefix})
		s := NewSite(routes, mount.Config{Root: root, Origin: deskOrigin, Prefix: prefix, OwnerOnly: on, Sessions: deskBrowser{d}}, NewPages(deskOrigin, "machine", "window", prefix))
		t.Cleanup(s.Shutdown)
		return s
	}
	call := func(s *Site, method, path, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host, r.RequestURI = strings.TrimPrefix(deskOrigin, "https://"), path
		r.Header = http.Header{"Cookie": {"tmt_door=owner"}, "Origin": {deskOrigin}, "Content-Type": {"application/json"}}
		if body == "" {
			r.Body, r.ContentLength = http.NoBody, 0
		}
		w := httptest.NewRecorder()
		if _, refused := s.Admit(r); refused != nil {
			respond(w, refused)
			return w
		}
		s.ServeHTTP(w, r)
		return w
	}
	off, on := site(false, confirmed), site(true, confirmed)
	for path, want := range map[string]int{"/page/": 200, "/page/abcd": 200, "/colab/": 308, "/colab/p/abcd": 308, "/p/abcd": 308, "/sdk/shell.js": 200} {
		if a, b := call(off, "GET", path, "").Code, call(on, "GET", path, "").Code; a != 404 || b != want {
			t.Errorf("%s = %d without and %d with the mount", path, a, b)
		}
	}
	for _, path := range []string{"/settings", "/remote/", "/remote/members", "/digest", "/read/abcd", "/remote/pair", "/sdk/pair-offer", "/sdk/settings-v1.js", "/design",
		prefix + "/x/-/diagnostics", prefix + "/x/-/limits", prefix + "/x/-/digest/24h", prefix + "/x/other/"} {
		for _, method := range []string{"GET", "POST"} {
			if got := call(on, method, path, "").Code; got != 404 {
				t.Errorf("%s %s = %d", method, path, got)
			}
		}
	}
	// A person types the bare address: it leads to the only thing here.
	if a, b, c := call(off, "GET", "/", ""), call(on, "GET", "/", ""), call(on, "POST", "/", ""); a.Code != 404 || b.Code != 302 || b.Header().Get("Location") != "/page/" || c.Code != 404 {
		t.Errorf("/ = %d, %d to %q, POST %d", a.Code, b.Code, b.Header().Get("Location"), c.Code)
	}
	lookup := func(s *Site, path string) string {
		return call(s, "POST", "/sdk/mount", `{"path":"`+path+`"}`).Body.String()
	}
	if got := lookup(off, "/page/"); !strings.Contains(got, `"mount":null`) || !strings.Contains(got, `"windowId":"window"`) {
		t.Errorf("lookup without the mount = %s", got)
	}
	if got := lookup(on, "/page/"); !strings.Contains(got, `"mount":"`+prefix+`/x/colab/"`) {
		t.Errorf("lookup = %s", got)
	}
	if got := lookup(on, "/remote/"); !strings.Contains(got, `"mount":null`) {
		t.Errorf("lookup of another page = %s", got)
	}

	// A Colab that describes more than its own page still adds only that page.
	modules := func(s *Site) []string {
		t.Helper()
		w := call(s, "GET", prefix+"/x/-/shell", "")
		var v struct {
			Modules []struct {
				Extension string `json:"extension"`
				Module    string `json:"module"`
			} `json:"modules"`
			MachineName string `json:"machineName"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.MachineName != "desk" {
			t.Fatalf("shell = %d %s", w.Code, w.Body)
		}
		names := []string{}
		for _, m := range v.Modules {
			names = append(names, m.Extension+"/"+m.Module)
		}
		return names
	}
	for name, row := range map[string]struct {
		site *Site
		want string
	}{"no mount": {off, ""}, "the owner's confirmed browser": {on, "colab/"}, "not confirmed": {site(true, other), ""}} {
		row.site.shell.source = describedColab{root}
		if got := strings.Join(modules(row.site), " "); got != row.want {
			t.Errorf("%s: modules = %q", name, got)
		}
	}
}

// The page on another device always names the machine that it shows.
func TestTheNetworkEntryAlwaysNamesTheMachine(t *testing.T) {
	for origin, want := range map[string]string{"https://desk.tail-example.ts.net:8443": "desk", "https://desk": "desk",
		"https://192.0.2.7:8443": "192.0.2.7", "https://[2001:db8::7]": "2001:db8::7"} {
		if got := hostLabel(origin); got != want {
			t.Errorf("%s = %q", origin, got)
		}
	}
}

type describedColab struct{ root string }

func (d describedColab) SocketIdentity(string) os.FileInfo {
	info, _ := os.Stat(d.root)
	return info
}
func (describedColab) Describe(context.Context, string) ([]byte, error) { return extended(design), nil }
