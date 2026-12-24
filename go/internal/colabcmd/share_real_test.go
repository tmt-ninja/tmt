//go:build colabshare

package colabcmd

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/shares"
)

// until runs a server until the test ends.
func until(t *testing.T, run func(context.Context) error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
}

func TestAPersonSharesAPageAndTakesItHome(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Plan", "--no-open")["pageId"].(string)
	run("block", "insert", id, "--type", "paragraph", "--text", "Start.")

	app, err := serve.ReadApp(fstest.MapFS{"index.html": {Data: []byte("<head></head>")}, "renderer.html": {Data: []byte("r")}, "mockup-renderer.html": {Data: []byte("m")}, "reader.html": {Data: []byte("<head></head>")}, "assets/app.js": {Data: []byte("a")}, "assets/recovery.js": {Data: []byte("r")}, "assets/app.css": {Data: []byte("body{}")}})
	if err != nil {
		t.Fatal(err)
	}
	service, err := serve.OpenShare(t.Context(), filepath.Join(t.TempDir(), "share"), c.exe, 0, app)
	if err != nil {
		t.Fatal(err)
	}
	until(t, service.Run)
	s, err := serve.Bind(t.Context(), c.root, c.exe, nil)
	if err != nil {
		t.Fatal(err)
	}
	until(t, func(ctx context.Context) error {
		context.AfterFunc(ctx, s.Stop)
		return s.Run(context.Background(), "attached")
	})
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
	refuse("HUMAN_REQUIRED", "tmt colab share start "+id+" --workspace home --yes", "share", "start", id, "--workspace", "home", "--yes")
	refuse("HUMAN_REQUIRED", "tmt colab share address "+id+" --view --mcp 'Robin R'", "share", "address", id, "--view", "--mcp", "Robin R")
	refuse("HUMAN_REQUIRED", "tmt colab share stop "+id, "share", "stop", id)

	c.person = func() bool { return true }
	refuse("COLAB_CONFIRMATION_REQUIRED", "the workspace home ("+service.Address()+"): 1 page, 0 pictures, 0 files, 0 bytes", "share", "start", id)
	refuse("COLAB_SHARE_NONE", "share start "+id, "share", "stop", id)
	first := run("share", "start", id, "--yes")
	if url := first["url"].(string); first["workspace"] != "home" || !strings.HasPrefix(url, service.Address()+"/") || !strings.Contains(url, "#") {
		t.Fatal(first)
	}
	refuse("COLAB_SHARE_EXISTS", "share address "+id, "share", "start", id, "--yes")
	refuse("COLAB_SHARED", "tmt colab share stop "+id, "block", "insert", id, "--type", "paragraph", "--text", "No.")
	refuse("COLAB_SHARED", "tmt colab share stop "+id, "delete", id, "--yes")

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
	refuse("COLAB_INPUT_INVALID", "Stop sharing", "share", "workspace", "remove", "home")
	if got := run("share", "stop", id); got["stopped"] != true || got["saved"] != nil {
		t.Fatal(got)
	}
	run("block", "insert", id, "--type", "paragraph", "--text", "Mine again.")
	if list, err := shares.Read(c.root); err != nil || len(list.Pages) != 0 {
		t.Fatal(list.Pages, err)
	}
	run("share", "workspace", "remove", "home")
}
