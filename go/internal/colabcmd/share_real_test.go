//go:build colabshare

package colabcmd

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
)

// shareServiceAt runs a share service with a folder of its own.
func shareServiceAt(t *testing.T, exe string, port int) (*serve.ShareService, func()) {
	t.Helper()
	return shareServiceIn(t, exe, filepath.Join(t.TempDir(), "share"), port)
}

func shareServiceIn(t *testing.T, exe, folder string, port int) (*serve.ShareService, func()) {
	t.Helper()
	app, err := serve.ReadApp(builtApp())
	if err != nil {
		t.Fatal(err)
	}
	service, err := serve.OpenShare(t.Context(), folder, exe, port, app)
	if err != nil {
		t.Fatal(err)
	}
	return service, until(t, service.Run)
}

// colabRuns has the command's own Colab served.
func colabRuns(t *testing.T, c *command) {
	t.Helper()
	s, err := serve.Bind(t.Context(), c.root, c.exe, nil)
	if err != nil {
		t.Fatal(err)
	}
	until(t, func(ctx context.Context) error {
		context.AfterFunc(ctx, s.Stop)
		return s.Run(context.Background(), "attached")
	})
}

// until runs a server until end, or until the test ends.
func until(t *testing.T, run func(context.Context) error) (end func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	end = sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	t.Cleanup(end)
	return end
}

func TestAPersonSharesAPageAndTakesItHome(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("create", "--title", "Plan", "--no-open")["pageId"].(string)
	run("block", "insert", id, "--type", "paragraph", "--text", "Start.")

	service, _ := shareServiceAt(t, c.exe, 0)
	colabRuns(t, c)
	refuse := func(code, want string, args ...string) {
		t.Helper()
		err := c.local(t.Context(), args)
		if err == nil {
			t.Fatalf("%v was not refused", args)
		}
		if got, text := c.refusal(args, err); got != code || !strings.Contains(text, want) {
			t.Errorf("%v: %s: %s", args, got, text)
		}
	}

	c.person = func() bool { return true }
	refuse("COLAB_SHARE_WORKSPACE_UNKNOWN", "share workspace ls", "share", "start", id, "--yes")
	run("share", "workspace", "add", "home", service.Address(), "--key-file", service.KeyPath())

	// An agent shares nothing and gets no address.
	c.person = func() bool { return false }
	refuse("HUMAN_REQUIRED", "tmt page share start "+id+" --workspace home --yes", "share", "start", id, "--workspace", "home", "--yes")
	refuse("HUMAN_REQUIRED", "tmt page share address "+id+" --view --mcp 'Robin R'", "share", "address", id, "--view", "--mcp", "Robin R")
	refuse("HUMAN_REQUIRED", "tmt page share stop "+id, "share", "stop", id)

	c.person = func() bool { return true }
	refuse("COLAB_CONFIRMATION_REQUIRED", "the workspace home ("+service.Address()+"): 1 page, 0 pictures, 0 files, 0 bytes", "share", "start", id)
	refuse("COLAB_SHARE_NONE", "share start "+id, "share", "stop", id)
	first := run("share", "start", id, "--yes")
	if url := first["url"].(string); first["workspace"] != "home" || !strings.HasPrefix(url, service.Address()+"/") || !strings.Contains(url, "#") {
		t.Fatal(first)
	}
	refuse("COLAB_SHARE_EXISTS", "share address "+id, "share", "start", id, "--yes")
	refuse("COLAB_SHARED", "tmt page share stop "+id, "block", "insert", id, "--type", "paragraph", "--text", "No.")
	refuse("COLAB_SHARED", "tmt page share stop "+id, "delete", id, "--yes")
	file := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(file, []byte("Notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	refuse("COLAB_SHARED", "tmt page share stop "+id, "attachment", "attach", id, file)
	c.out.(*bytes.Buffer).Reset()
	if err := c.local(t.Context(), []string{"attachment", "pending"}); err != nil || strings.Contains(c.out.(*bytes.Buffer).String(), id) {
		t.Fatal("a refused file waits", err, c.out)
	}

	agent := run("share", "address", id, "--view", "--mcp", "Robin R")
	mcp := agent["address"].(object)
	if mcp["right"] != "view" || mcp["client"] != "mcp" || mcp["name"] != "Robin R" || !strings.Contains(agent["url"].(string), "/mcp/") {
		t.Fatal(agent)
	}
	if again := run("share", "url", id, mcp["id"].(string)[:8]); again["url"] != agent["url"] {
		t.Fatal(again)
	}

	// Anybody may see what is shared, without a secret.
	c.person = func() bool { return false }
	run("share", "ls")
	list := c.out.(*bytes.Buffer).String()
	_, secret, _ := strings.Cut(first["url"].(string), "#")
	if !strings.Contains(list, mcp["id"].(string)) || strings.Contains(list, secret) || strings.Contains(list, "/mcp/") {
		t.Fatal(list)
	}
	if info, err := os.Stat(filepath.Join(c.root, "colab", "shares.json")); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatal(info, err)
	}

	c.person = func() bool { return true }
	run("share", "end", id, mcp["id"].(string))
	refuse("COLAB_SHARE_ADDRESS_UNKNOWN", "share ls "+id, "share", "url", id, mcp["id"].(string))
	refuse("COLAB_INPUT_INVALID", "tmt page share stop PAGE", "share", "workspace", "remove", "home")
	if got := run("share", "stop", id); got["stopped"] != true || got["saved"] != nil {
		t.Fatal(got)
	}
	run("block", "insert", id, "--type", "paragraph", "--text", "Mine again.")
	if list, err := shares.Read(c.root); err != nil || len(list.Pages) != 0 {
		t.Fatal(list.Pages, err)
	}
	run("share", "workspace", "remove", "home")
}

func TestAPersonOpensAPageWhoseServiceHasANewFolder(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("create", "--title", "Plan", "--no-open")["pageId"].(string)
	first, end := shareServiceAt(t, c.exe, 0)
	colabRuns(t, c)
	c.person = func() bool { return true }
	run("share", "workspace", "add", "home", first.Address(), "--key-file", first.KeyPath())
	run("share", "start", id, "--yes")
	refuse := func(code, want string, args ...string) {
		t.Helper()
		err := c.local(t.Context(), args)
		if err == nil {
			t.Fatalf("%v was not refused", args)
		}
		if got, text := c.refusal(args, err); got != code || !strings.Contains(text, want) {
			t.Errorf("%v: %s: %s", args, got, text)
		}
	}
	refuse("COLAB_SHARE_STILL_THERE", "Run tmt page share stop "+id+",", "share", "stop", id, "--keep-local", "--yes")
	refuse("COLAB_INPUT_INVALID", "--keep-local", "share", "stop", id, "--yes")
	port := first.Address()[strings.LastIndex(first.Address(), ":")+1:]
	end()
	refuse("COLAB_SHARE_UNREACHABLE", "share stop "+id+" --keep-local", "share", "stop", id)
	refuse("COLAB_SHARE_UNREACHABLE", "addresses may still open. The page stays read-only here.", "share", "stop", id)
	refuse("COLAB_SHARE_UNREACHABLE", "the workspace home, at "+first.Address()+",", "share", "stop", id)

	n, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	shareServiceAt(t, c.exe, n) // the same address, with another key
	refuse("COLAB_SHARE_LOST", "share stop "+id+" --keep-local", "share", "stop", id)
	c.person = func() bool { return false }
	refuse("HUMAN_REQUIRED", "tmt page share stop "+id+" --keep-local --yes", "share", "stop", id, "--keep-local", "--yes")
	c.person = func() bool { return true }
	refuse("COLAB_CONFIRMATION_REQUIRED", "all that was written since the page was shared", "share", "stop", id, "--keep-local")
	refuse("COLAB_SHARED", "share stop "+id, "block", "insert", id, "--type", "paragraph", "--text", "No.")
	if got := run("share", "stop", id, "--keep-local", "--yes"); got["keptLocal"] != true || got["unconfirmed"] != true || got["stopped"] != false {
		t.Fatal(got)
	}
	run("block", "insert", id, "--type", "paragraph", "--text", "Mine.")
	remove := []string{"share", "workspace", "remove", "home"}
	refuse("COLAB_CONFIRMATION_REQUIRED", "in a terminal", remove...)
	c.person = func() bool { return false }
	refuse("HUMAN_REQUIRED", "tmt page share workspace remove home", remove...)
	c.person = func() bool { return true }
	before, err := shares.Read(c.root)
	if err != nil {
		t.Fatal(err)
	}
	address := first.Address() + "/" + before.Unconfirmed[0].Remote
	asked, yes := "", false
	c.ask = func(question string) (bool, error) { asked = question; return yes, nil }
	refuse("COLAB_CONFIRMATION_REQUIRED", "Nothing was removed", remove...)
	for _, want := range []string{id, `"Plan"`, address, "may still be online", "can no longer close them", "does not take this workspace's key"} {
		if !strings.Contains(asked, want) {
			t.Errorf("no %q in %s", want, asked)
		}
	}
	yes = true
	run(remove...)
	after, err := shares.Read(c.root)
	if err != nil || len(after.List) != 0 || len(after.Unconfirmed) != 0 || len(after.Left) != 1 {
		t.Fatal(after, err)
	}
	if x := after.Left[0]; x.Address != address || x.Title != "Plan" || x.At.IsZero() || x.Answer == "" {
		t.Error(x)
	}
	run("delete", id, "--yes")
	c.json = false
	list := func() string {
		c.out.(*bytes.Buffer).Reset()
		if err := c.local(t.Context(), []string{"share", "ls"}); err != nil {
			t.Fatal(err)
		}
		return c.out.(*bytes.Buffer).String()
	}
	if text := list(); !strings.Contains(text, "May still be online") || !strings.Contains(text, address) || !strings.Contains(text, "tmt page share forget "+id) {
		t.Error(text)
	}
	c.person = func() bool { return false }
	refuse("HUMAN_REQUIRED", "tmt page share forget "+id, "share", "forget", id)
	c.person = func() bool { return true }
	if err := c.local(t.Context(), []string{"share", "forget", id}); err != nil {
		t.Fatal(err)
	}
	if text := list(); !strings.Contains(text, "No page is shared.") {
		t.Error(text)
	}
}

// The service comes back while the question stands, and can delete its copy.
func TestAWorkspaceStaysWhenItsServiceAnswersAgain(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Plan", "--no-open")["pageId"].(string)
	folder := filepath.Join(t.TempDir(), "share")
	service, end := shareServiceIn(t, c.exe, folder, 0)
	colabRuns(t, c)
	c.person = func() bool { return true }
	run("share", "workspace", "add", "home", service.Address(), "--key-file", service.KeyPath())
	run("share", "start", id, "--yes")
	port, err := strconv.Atoi(service.Address()[strings.LastIndex(service.Address(), ":")+1:])
	if err != nil {
		t.Fatal(err)
	}
	end()
	run("share", "stop", id, "--keep-local", "--yes")
	asked := 0
	c.ask = func(string) (bool, error) {
		asked++
		shareServiceIn(t, c.exe, folder, port)
		return true, nil
	}
	remove := []string{"share", "workspace", "remove", "home"}
	for range 2 { // the second time it answers before anything is asked
		err := c.local(t.Context(), remove)
		if err == nil {
			t.Fatal("it is gone")
		}
		if _, text := c.refusal(remove, err); !strings.Contains(text, "its service answers") || !strings.Contains(text, id) || asked != 1 {
			t.Fatal(asked, text)
		}
	}
	run("share", "stop", id)
	run(remove...)
	if list, err := shares.Read(c.root); err != nil || len(list.List)+len(list.Left) != 0 {
		t.Fatal(list, err)
	}
}

func TestAPersonHearsWhenTheEndOfASharingIsNotConfirmed(t *testing.T) {
	c, run := testLocalCommand(t)
	folder := filepath.Join(t.TempDir(), "share")
	service, end := shareServiceIn(t, c.exe, folder, 0)
	colabRuns(t, c)
	c.person = func() bool { return true }
	run("share", "workspace", "add", "home", service.Address(), "--key-file", service.KeyPath())
	share := func(title string) (id, url string) {
		id = run("create", "--title", title, "--no-open")["pageId"].(string)
		return id, run("share", "start", id, "--yes")["url"].(string)
	}
	one, oneURL := share("One")
	two, _ := share("Two")
	say := func(args ...string) string {
		t.Helper()
		c.json = false
		defer func() { c.json = true }()
		c.out.(*bytes.Buffer).Reset()
		if err := c.local(t.Context(), args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		return c.out.(*bytes.Buffer).String()
	}
	has := func(text string, parts ...string) {
		t.Helper()
		for _, part := range parts {
			if !strings.Contains(text, part) {
				t.Errorf("no %q in %s", part, text)
			}
		}
	}
	end()
	if got := run("share", "stop", one, "--keep-local", "--yes"); got["stopped"] != false || got["unconfirmed"] != true || got["keptLocal"] != true {
		t.Error(got)
	}
	text := say("share", "stop", two, "--keep-local", "--yes")
	has(text, "open here again", "could not be reached", "an old address may still show the copy", "tmt page share stop "+two)
	if strings.Contains(text, "no longer shared") {
		t.Error(text)
	}
	run("block", "insert", one, "--type", "paragraph", "--text", "Mine.")
	has(say("share", "ls"), one, two, "not shared", "did not say that it ended")
	stop := []string{"share", "stop", one}
	if err := c.local(t.Context(), stop); err == nil {
		t.Error("ended without its service")
	} else if code, text := c.refusal(stop, err); code != "COLAB_SHARE_UNREACHABLE" || strings.Contains(text, "--keep-local") {
		t.Error(code, text)
	} else {
		has(text, "open here already", "the workspace home, at "+service.Address(), "the page stays on the list", "tmt page share workspace remove home")
	}

	port, err := strconv.Atoi(service.Address()[strings.LastIndex(service.Address(), ":")+1:])
	if err != nil {
		t.Fatal(err)
	}
	service, end = shareServiceIn(t, c.exe, folder, port)
	open := func() int {
		t.Helper()
		address, secret, _ := strings.Cut(oneURL, "#")
		r, err := http.NewRequestWithContext(t.Context(), "GET", strings.Replace(address, service.Address(), service.Address()+"/api/guest", 1), nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", "Bearer "+secret)
		answer, err := http.DefaultClient.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		answer.Body.Close()
		return answer.StatusCode
	}
	if got := open(); got != 200 {
		t.Fatal("the old address was to be open still:", got)
	}
	if got := run("share", "stop", one); got["stopped"] != true || got["unconfirmed"] != nil {
		t.Error(got)
	}
	if got := open(); got != 401 {
		t.Error(got)
	}
	has(say("share", "stop", two), "nobody can open its addresses any more")
	has(say("share", "ls"), "No page is shared.")
	run("share", "start", one, "--yes")
	end()
	closed := shares.Page{ID: one, Workspace: "home", Remote: newID(), State: shares.AtHome}
	_, err = shares.Change(t.Context(), c.root, func(w *shares.Workspaces) error { w.Unconfirmed = append(w.Unconfirmed, closed); return nil })
	if err != nil {
		t.Fatal(err)
	}
	has(say("share", "stop", one, "--keep-local", "--yes"), "it is not known whether the sharing has ended", "Another online copy of this page is not deleted yet")
	_, err = shares.Change(t.Context(), c.root, func(w *shares.Workspaces) error { w.Confirm(closed); return nil })
	if err != nil {
		t.Fatal(err)
	}
	other, _ := shareServiceAt(t, c.exe, 0)
	run("share", "workspace", "add", "club", other.Address(), "--key-file", other.KeyPath())
	run("share", "start", one, "--workspace", "club", "--yes")
	if got := run("share", "stop", one); got["stopped"] != true || got["unconfirmed"] != true {
		t.Error(got)
	}
	run("share", "start", one, "--workspace", "club", "--yes")
	has(say("share", "stop", one), "no longer shared", "An earlier sharing", "tmt page share stop "+one)
	run("read", one)
	has(c.out.(*bytes.Buffer).String(), "Mine.")
	run("delete", one, "--yes")
	has(say("share", "ls", one), "did not say that it ended")
	remove := []string{"share", "workspace", "remove", "home"}
	if err := c.local(t.Context(), remove); err == nil {
		t.Error("the workspace of a copy that may be there is gone")
	} else {
		_, text := c.refusal(remove, err)
		has(text, "Nothing was removed", one, "may still be online")
	}
	has(say("share", "ls", one), "did not say that it ended")
}

func TestTheListSaysThatAStartIsAtWork(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("create", "--title", "Plan", "--no-open")["pageId"].(string)
	service, _ := shareServiceAt(t, c.exe, 0)
	colabRuns(t, c)
	c.person = func() bool { return true }

	target, err := url.Parse(service.Address())
	if err != nil {
		t.Fatal(err)
	}
	arrived, goOn := make(chan struct{}, 1), make(chan struct{})
	release := sync.OnceFunc(func() { close(goOn) })
	forward := httputil.NewSingleHostReverseProxy(target)
	var another atomic.Bool
	forward.ModifyResponse = func(r *http.Response) error {
		if r.Request.URL.Path != "/owner/pages" || !another.Load() {
			return nil
		}
		raw, err := io.ReadAll(r.Body)
		raw = bytes.Replace(raw, []byte(`"addresses":[`), []byte(`"addresses":[{"id":"an\u001bID","kind":"mcp\n","name":"Kim\u202e \u001bR"},`), 1)
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(raw)), int64(len(raw))
		r.Header.Set("Content-Length", strconv.Itoa(len(raw)))
		return err
	}
	way := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.Count(r.URL.Path, "/") == 3 { // the page itself
			arrived <- struct{}{}
			<-goOn
		}
		r.Host = target.Host
		forward.ServeHTTP(w, r)
	}))
	t.Cleanup(way.Close)
	t.Cleanup(release)
	run("share", "workspace", "add", "home", way.URL, "--key-file", service.KeyPath())

	starting := &command{root: c.root, exe: c.exe, core: c.core, out: &bytes.Buffer{}, json: true, start: c.start, person: c.person}
	started := make(chan error, 1)
	go func() { started <- starting.local(t.Context(), []string{"share", "start", id, "--yes"}) }()
	select {
	case <-arrived:
	case err := <-started:
		t.Fatal("the start did not wait:", err)
	}
	list := func() string {
		t.Helper()
		c.json = false
		c.out.(*bytes.Buffer).Reset()
		if err := c.local(t.Context(), []string{"share", "ls"}); err != nil {
			t.Fatal(err)
		}
		return c.out.(*bytes.Buffer).String()
	}
	if text := list(); !strings.Contains(text, "being shared or brought back now") || strings.Contains(text, "share stop") {
		t.Error(text)
	}
	c.json = true
	if row := run("share", "ls")["pages"].([]any)[0].(object); row["busy"] != true {
		t.Error(row)
	}
	release()
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	if text := list(); strings.Contains(text, "now;") || !strings.Contains(text, "edit") {
		t.Error(text)
	}
	another.Store(true)
	if text := list(); !strings.Contains(text, "\n  an ID  view  mcp  Kim R\n") {
		t.Errorf("a name is not shown as a title is: %q", text)
	}
}

// builtApp is the least that passes for a built browser app.
func builtApp() fstest.MapFS {
	return fstest.MapFS{"index.html": {Data: []byte("<head></head>")}, "renderer.html": {Data: []byte("r")}, "mockup-renderer.html": {Data: []byte("m")}, "reader.html": {Data: []byte("<head></head>")}, "assets/app.js": {Data: []byte("a")}, "assets/recovery.js": {Data: []byte("r")}, "assets/app.css": {Data: []byte("body{}")}}
}
