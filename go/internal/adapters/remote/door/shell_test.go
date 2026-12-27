package door

import (
	"context"
	"encoding/json/v2"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const design = `{"id":"design","rootAppFamily":"/design","rail":{"label":"Design","icon":"palette","path":"/design/","order":3},"menu":[{"id":"library","label":"Library","path":"/design/library"}],"settings":[{"id":"prefs","label":"Preferences","path":"/design/settings"}],"entry":"/design/app.js"}`

func extended(extra string) []byte {
	return []byte(strings.TrimSuffix(goodDescription, "}") + `,"homePage":"/home","modules":[` + extra + `]}`)
}
func TestRootClaimsAndCollectionBounds(t *testing.T) {
	for _, f := range []string{"", "/", "//design", "/d/", "/d/a", "/../d", "/%64", "/__", "/sdk", "/x", "/r", "/read", "/pair", "/p", "/join", "/page", "/colab", "/remote", "/digest", "/settings", "/" + strings.Repeat("a", 33)} {
		if _, ok := description(extended(strings.Replace(design, "/design", f, 1))); ok {
			t.Error(f)
		}
	}
	for _, bad := range []string{design + "," + design, strings.Replace(design, "library", "Library", 1), strings.Replace(design, "3", "1000", 1), strings.Replace(design, "palette", "", 1)} {
		if _, ok := description(extended(bad)); ok {
			t.Error(bad)
		}
	}
	for key, n := range map[string]int{"menu": 24, "settings": 16, "home": 8} {
		var raw map[string]any
		if err := json.Unmarshal([]byte(goodDescription), &raw); err != nil {
			t.Fatal(err)
		}
		var items []map[string]string
		for i := 0; i <= n; i++ {
			field := "label"
			if key == "home" {
				field = "title"
			}
			items = append(items, map[string]string{"id": string(rune('a' + i)), field: strings.Repeat("b", 40), "path": "/" + strings.Repeat("z", 255)})
		}
		for _, size := range []int{n, n + 1, n} {
			raw[key] = items[:size]
			b, _ := json.Marshal(raw)
			_, ok := description(b)
			if ok != (size == n && items[1]["id"] != "a") {
				t.Error(key, size, ok)
			}
			if size == n+1 {
				items[1]["id"] = "a"
			}
		}
	}
	for _, count := range []string{`{"value":0,"kind":"plain"}`, `{"value":9999,"kind":"needs-you"}`, "null", `{"value":10000,"kind":"plain"}`, `{"value":3,"kind":"other"}`} {
		_, ok := description([]byte(strings.Replace(goodDescription, `"id":`, `"count":`+count+`,"id":`, 1)))
		if ok != (strings.HasPrefix(count, `{"value":0`) || strings.HasPrefix(count, `{"value":9999`)) {
			t.Error(count)
		}
	}
}
func TestModulePathsAndConflictFallback(t *testing.T) {
	d, ok := description(extended(design))
	if !ok {
		t.Fatal("valid extra refused")
	}
	for _, name := range []string{"colab", "studio"} {
		ms := compose("http://local", "/base/", map[string]*declaration{name: &d})
		if len(ms) != 3 {
			t.Fatal(len(ms))
		}
		primary, extra, remote := ms[0], ms[1], ms[2]
		if primary.Module != "" || primary.Extension != name || *primary.HomePage != "http://local/base/"+name+"/home" || extra.Module != "design" || extra.Rail.Path != "http://local/design/" || extra.Menu[0].Path != "http://local/design/library" || extra.Settings[0].Path != "http://local/design/settings" || *extra.Entry != "http://local/base/"+name+"/design/app.js" || remote.Settings[0].Label != "My Remotes" || remote.Rail.Path != "http://local/remote/" {
			t.Error(ms)
		}
	}
	ms := compose("", "/base/", map[string]*declaration{"colab": &d, "studio": &d})
	for _, m := range ms[:4] {
		if m.RootAppFamily != "" || !strings.HasPrefix(m.Rail.Path, "/base/"+m.Extension+"/") {
			t.Error(m)
		}
	}
	fallback, ok := description(extended(strings.Replace(strings.Replace(design, "palette", "other", 1), "/design/app.js", "//evil/a.js", 1)))
	if !ok || fallback.Modules[0].Entry != nil || fallback.Modules[0].Rail.Icon != "box" {
		t.Error("fallback")
	}
}

type source struct {
	mu   sync.Mutex
	id   os.FileInfo
	read func(context.Context, string) ([]byte, error)
}

func (f *source) SocketIdentity(string) os.FileInfo                         { f.mu.Lock(); defer f.mu.Unlock(); return f.id }
func (f *source) Describe(ctx context.Context, name string) ([]byte, error) { return f.read(ctx, name) }
func identity(t *testing.T) os.FileInfo {
	t.Helper()
	v, err := os.Stat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func TestFailedRefreshDoesNotRenewOrCrossSocketIdentity(t *testing.T) {
	var calls atomic.Int32
	f := &source{id: identity(t), read: func(context.Context, string) ([]byte, error) {
		if calls.Add(1) == 1 {
			return extended(design), nil
		}
		return nil, os.ErrClosed
	}}
	s := newShell("", "/base/", f)
	defer s.stop()
	start := time.Now()
	var age time.Duration
	s.now = func() time.Time { return start.Add(age) }
	for _, row := range []struct {
		at    time.Duration
		want  int
		calls int32
	}{{0, 3, 1}, {4, 3, 1}, {5, 3, 2}, {30, 3, 3}, {31, 1, 4}} {
		age = row.at * time.Second
		if got := s.snapshot(t.Context()); len(got) != row.want || calls.Load() != row.calls {
			t.Fatal(row, got, calls.Load())
		}
	}
}
func TestConcurrentRefreshCoalescesAndFencesReplacement(t *testing.T) {
	entered := make(chan string, 4)
	release := make(chan struct{})
	f := &source{id: identity(t), read: func(ctx context.Context, name string) ([]byte, error) {
		entered <- name
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
			return extended(design), nil
		}
	}}
	s := newShell("", "/base/", f)
	defer s.stop()
	s.entries["studio"] = &cached{}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if len(s.snapshot(ctx)) != 1 {
		t.Fatal("waited for slow sources")
	}
	seen := map[string]bool{}
	for range 2 {
		select {
		case name := <-entered:
			seen[name] = true
		case <-time.After(time.Second):
			t.Fatal("serialized")
		}
	}
	if len(seen) != 2 {
		t.Fatal(seen)
	}
	f.mu.Lock()
	f.id = identity(t)
	f.mu.Unlock()
	s.snapshot(ctx)
	close(release)
	s.workers.Wait()
	if len(entered) != 0 || s.entries["colab"].good != nil || s.entries["studio"].good != nil {
		t.Fatal("duplicate or stale callback")
	}
	if len(s.snapshot(t.Context())) != 5 {
		t.Fatal("replacement did not refresh")
	}
}
func TestShutdownCancelsAndJoinsPendingDescribe(t *testing.T) {
	entered, exited := make(chan struct{}), make(chan struct{})
	f := &source{id: identity(t), read: func(ctx context.Context, _ string) ([]byte, error) {
		close(entered)
		<-ctx.Done()
		close(exited)
		return extended(design), nil
	}}
	s := newShell("", "/base/", f)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	s.snapshot(ctx)
	<-entered
	s.stop()
	select {
	case <-exited:
	default:
		t.Fatal("worker survived")
	}
	if len(s.snapshot(t.Context())) != 0 || s.entries["colab"].good != nil {
		t.Error("late publication")
	}
}

func TestDescriptionRejectsEveryUntrustedPathAndField(t *testing.T) {
	const sample = `{"version":1,"rail":{"order":999,"label":"Valid","icon":"future-icon","path":"/rail"},"menu":[{"id":"pages","label":"<b>Pages</b>","path":"/menu","group":"Group","count":{"value":2,"kind":"needs-you"}}],"settings":[{"id":"prefs","label":"Prefs","path":"/prefs"}],"needsYou":9999,"home":[{"id":"latest","title":"Latest","path":"/latest"}],"homePage":"/index"}`
	good, ok := description([]byte(sample))
	if !ok || good.Rail.Icon != "box" || good.Menu[0].Label != "<b>Pages</b>" {
		t.Fatal("valid declaration")
	}
	for _, field := range []string{"/rail", "/menu", "/prefs", "/latest", "/index"} {
		for _, bad := range []string{"..", "/../x", "/a/../b", "//evil", "/a//b", "https://evil/x", "/x?q=1", "/x#hash", "/%2e%2e/x", `/a\\b`, "/" + strings.Repeat("x", 256)} {
			if _, ok := description([]byte(strings.Replace(sample, field, bad, 1))); ok {
				t.Error(field, bad)
			}
		}
	}
	for _, r := range [][2]string{{`"version":1`, `"version":2`}, {`"version":1`, `"version":1,"version":1`}, {"Valid", `bad\n`}, {"Valid", strings.Repeat("界", 17)}, {"<b>Pages</b>", strings.Repeat("x", 41)}, {"Group", strings.Repeat("x", 25)}, {`"Group"`, "null"}, {"9999", "-1"}, {"pages", strings.Repeat("x", 33)}, {"future-icon", "<svg>"}, {"future-icon", "https://outside"}, {`"order":999`, `"order":999,"active":true`}} {
		if _, ok := description([]byte(strings.Replace(sample, r[0], r[1], 1))); ok {
			t.Error(r)
		}
	}
	for _, bad := range [][]byte{{255}, []byte(sample + strings.Repeat(" ", 16385))} {
		if _, ok := description(bad); ok {
			t.Error("invalid encoding or size")
		}
	}
}
func TestPageRouteFollowsMountedDescription(t *testing.T) {
	d, site := fixture(t)
	var advertised atomic.Bool
	f := &source{id: identity(t), read: func(context.Context, string) ([]byte, error) {
		if advertised.Load() {
			return []byte(strings.TrimSuffix(goodDescription, "}") + `,"pageRoute":true}`), nil
		}
		return []byte(goodDescription), nil
	}}
	site.shell.stop()
	site.shell = newShell(d.Origin, site.Mounts.Base(), f)
	start(t, d, site)
	for _, current := range []bool{false, true, false} {
		advertised.Store(current)
		id := identity(t)
		f.mu.Lock()
		f.id = id
		f.mu.Unlock()
		for _, method := range []string{"GET", "HEAD"} {
			for _, path := range []string{"/colab", "/colab/", "/colab/p/W-7", "/colab/pages/abcd", "/colab/short/abcd", "/p/abcd"} {
				want := "/page/"
				switch {
				case strings.HasSuffix(path, "W-7"):
					want += "W-7"
				case strings.HasSuffix(path, "abcd"):
					want += "abcd"
				}
				if !current {
					if path != "/p/abcd" {
						h, b := split(t, exchange(t, d, request(d, method, path+"?tabs=%2f%2F", "", ""), 200))
						if strings.Contains(h, "location:") || method == "GET" && b != shellPage || method == "HEAD" && b != "" {
							t.Fatalf("%s %s: %s", method, path, h)
						}
						continue
					}
					want = "/colab/p/abcd"
				}
				h, b := split(t, exchange(t, d, request(d, method, path+"?tabs=%2f%2F", "", ""), 308))
				if b != "" || !strings.Contains(h, "location: "+want+"?tabs=%2f%2F\r\n") {
					t.Fatalf("advertised=%v %s %s: %s", current, method, path, h)
				}
			}
		}
		raw, err := json.Marshal(site.shell.snapshot(t.Context()))
		if err != nil || strings.Contains(string(raw), "pageRoute") {
			t.Fatalf("description-only field in shell %s %v", raw, err)
		}
	}
}

func TestDeclaredRootResolvesThroughTheSameShellCache(t *testing.T) {
	d, s, a := ownerSite(t, "")
	f := &source{id: identity(t), read: func(context.Context, string) ([]byte, error) { return extended(design), nil }}
	s.shell.stop()
	s.shell = newShell(d.Origin, s.Mounts.Base(), f)
	start(t, d, s)
	_, b := split(t, exchange(t, d, request(d, "GET", "/design/library?view=%2F", "", ""), 200))
	if b != shellPage || a.calls.Load() != 0 {
		t.Fatal("public root must only serve the static shell")
	}
	_, b = split(t, exchange(t, d, request(d, "POST", "/sdk/mount", "Origin: "+d.Origin+"\r\n"+jsonType, `{"path":"/design/library#test"}`), 200))
	if !strings.Contains(b, `"extension":"colab"`) {
		t.Fatal(b)
	}
	_, b = split(t, exchange(t, d, request(d, "GET", prefix+"/x/-/shell", ownerCookie, ""), 200))
	if !strings.HasPrefix(b, `{"modules":[{"extension":"colab","homePage":`) || !strings.Contains(b, d.Origin+prefix+"/x/colab/design/app.js") || !strings.Contains(b, d.Origin+"/design/library") {
		t.Error(b)
	}
	exchange(t, d, request(d, "GET", "/design/library", "Origin: null\r\n", ""), 403)
	exchange(t, d, request(d, "POST", "/design/library", "", ""), 404)
}
