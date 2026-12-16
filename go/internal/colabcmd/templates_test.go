package colabcmd

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
)

func TestTemplateDefaultAndRemoval(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "ct-")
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
			t.Fatalf("%s: %v", args, err)
		}
		var result object
		if err := json.Unmarshal(buf.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	if got := run("template", "default"); got["default"] != "starter" || len(got) != 1 {
		t.Fatal(got)
	}
	if got := run("template", "default", "board"); got["changed"] != true || got["default"] != "board" {
		t.Fatal(got)
	}
	if err := c.local(t.Context(), []string{"template", "remove", "board"}); err == nil || err.Error() != "COLAB_TEMPLATE_BUILT_IN" {
		t.Fatal(err)
	}
	if got := run("template", "default", "--reset"); got["default"] != "starter" {
		t.Fatal(got)
	}
	c.stdin = bytes.NewBufferString("<p>Weekly</p>")
	id := run("page", "create", "--html", "--layout", "column", "--reason", "Weekly plan", "--file", "-", "--title", "Planning", "--no-open")["pageId"].(string)
	mark := func(name string) {
		t.Helper()
		_, err := serve.Edit(t.Context(), root, exe, id, newID(), func(*page.View) (colabdecoder.ContentEdit, error) {
			return colabdecoder.ContentEdit{Structured: object{"kind": "template", "action": "template.set", "body": object{"name": name, "description": "Plan"}}}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	mark("weekly")
	if got := run("template", "default", id[:8]); got["id"] != id || got["default"] != "weekly" {
		t.Fatal(got)
	}
	mark("renamed")
	if got := run("template", "default"); got["id"] != id || got["default"] != "renamed" {
		t.Fatal(got)
	}
	if err := c.local(t.Context(), []string{"template", "remove", "weekly"}); err == nil || err.Error() != "COLAB_TEMPLATE_UNKNOWN" {
		t.Fatal(err)
	}
	got := run("template", "remove", "renamed")
	if got["pageId"] != id || got["defaultReset"] != true || got["changed"] != true || got["revision"] == nil {
		t.Fatal(got)
	}
	if got := run("template", "default"); got["default"] != "starter" || len(got) != 1 {
		t.Fatal(got)
	}
}
