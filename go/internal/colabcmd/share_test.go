package colabcmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

func TestShareRequiresConfirmationAtObservedRevision(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "sh-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	c := command{root: root, exe: exe, core: "/nonexistent/tmt", out: &buf, json: true}
	run := func(args ...string) object {
		t.Helper()
		buf.Reset()
		if err := c.local(t.Context(), args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		var result object
		if err := json.Unmarshal(buf.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	id := run("page", "create", "--title", "Review", "--no-open")["pageId"].(string)
	refuse := func(kind, mode string) {
		t.Helper()
		buf.Reset()
		err := c.local(t.Context(), []string{"share", kind, id, mode})
		if err == nil || err.Error() != "COLAB_CONFIRMATION_REQUIRED" || buf.Len() != 0 {
			t.Fatalf("%s %s: %v", kind, mode, err)
		}
	}
	refuse("mode", "link")
	receipt := run("share", "mode", id[:8], "link", "--yes")
	if len(receipt) != 4 || receipt["pageId"] != id || receipt["membershipHead"].(object)["statementHash"] == nil {
		t.Fatal(receipt)
	}
	s, err := serve.Bind(t.Context(), root, exe, nil)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.Run(t.Context(), "attached") }()
	defer func() {
		s.Stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	verify := func(mode, history string) string {
		t.Helper()
		got, err := s.Catalog(t.Context())
		if err != nil || len(got.Pages) != 1 || got.Pages[0].Sharing != mode || got.Pages[0].History != history {
			t.Fatalf("%+v %v", got, err)
		}
		return got.Revision
	}
	rev := verify("link", "shared")
	refuse("mode", "public")
	if verify("link", "shared") != rev {
		t.Fatal("refused change advanced the head")
	}
	receipt = run("share", "mode", id, "private")
	if receipt["expectedRevision"] != rev || receipt["membershipHead"].(object)["revision"] != verify("private", "shared") {
		t.Fatal(receipt)
	}
	if _, _, err := serve.Manage(t.Context(), root, exe, serve.Management{Space: s.Space(), Page: id, Revision: rev, Operation: "page.share", ID: newID()}); !errors.Is(err, colabstore.ErrConflict) {
		t.Fatalf("stale selection: %v", err)
	}
	run("share", "history", id, "current")
	verify("private", "current")
	refuse("history", "shared")
	run("share", "history", id, "shared", "--yes")
	verify("private", "shared")
}
