package colabcmd

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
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

func TestTemplateSaveAndList(t *testing.T) {
	c, run := testLocalCommand(t)
	create := func(title string) string {
		c.stdin = bytes.NewBufferString("<!-- Keep\n this --><p>Weekly</p><!-- --><!-- Next -->")
		return run("page", "create", "--html", "--layout", "column", "--reason", "Weekly plan", "--file", "-", "--title", title, "--no-open")["pageId"].(string)
	}
	id, other := create("Planning"), create("Other")
	block := run("page", "create", "--title", "Block", "--no-open")["pageId"].(string)
	first := run("template", "save", id[:8], "--name=weekly")
	if first["pageId"] != id || first["rules"] != float64(2) || first["layout"] != "column" || first["description"] != "Planning" || first["changed"] != true {
		t.Fatal(first)
	}
	for _, tc := range []struct{ page, name, desc, code string }{
		{other, "weekly", "", "NAME_TAKEN"},
		{other, "board", "", "NAME_RESERVED"},
		{id, "New", "", "NAME_INVALID"},
		{id, "renamed", " blank", "DESCRIPTION_INVALID"},
		{id, "renamed", strings.Repeat("界", 67), "DESCRIPTION_INVALID"},
		{block, "my-blocks", "", "UNSUPPORTED"},
	} {
		err := c.local(t.Context(), []string{"template", "save", tc.page, "--name", tc.name, "--description", tc.desc})
		if err == nil || err.Error() != "COLAB_TEMPLATE_"+tc.code {
			t.Fatal(tc, err)
		}
	}
	repeated := run("template", "save", id, "--name", "weekly")
	if repeated["revision"] != first["revision"] || repeated["description"] != "Planning" || repeated["changed"] != false {
		t.Fatal(repeated)
	}
	s, err := serve.Bind(t.Context(), c.root, c.exe, nil)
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
	run("template", "save", id, "--name", "new", "--description", "Plan")
	got := run("template", "save", id, "--name", "renamed")
	if got["description"] != "Plan" || got["changed"] != true {
		t.Fatal(got)
	}
	list := run("template", "list")["templates"].([]any)
	last := list[len(list)-1].(object)
	if len(list) != 7 || last["id"] != id || last["name"] != "renamed" || last["summary"] != "Plan" {
		t.Fatal(list)
	}
}

func TestTemplateSaveCompetingNames(t *testing.T) {
	c, run := testLocalCommand(t)
	create := func(title string) string {
		c.stdin = strings.NewReader("<p>Original</p>")
		return run("page", "create", "--html", "--layout", "column", "--reason", "Report", "--file", "-", "--title", title, "--no-open")["pageId"].(string)
	}
	a, b := create("First"), create("Second")
	type result struct {
		id  string
		err error
	}
	start, done := make(chan struct{}), make(chan result, 2)
	for _, id := range []string{a, b} {
		go func() {
			<-start
			_, err := serve.SaveTemplate(t.Context(), c.root, c.exe, id, newID(), "weekly", nil)
			done <- result{id, err}
		}()
	}
	close(start)
	won, lost := <-done, <-done
	if won.err != nil {
		won, lost = lost, won
	}
	if won.err != nil || lost.err == nil || lost.err.Error() != "COLAB_TEMPLATE_NAME_TAKEN" {
		t.Fatal(won.err, lost.err)
	}
	for _, id := range []string{a, b} {
		read := run("page", "read", id)
		mark, _ := read["template"].(object)
		if (mark["name"] == "weekly") != (won.id == id) || read["source"] != "<p>Original</p>" {
			t.Fatal(id, read)
		}
	}
}
