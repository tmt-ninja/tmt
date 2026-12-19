package colabcmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"github.com/tmt-ninja/tmt/go/test/colabpages"
)

func TestTemplateDefaultAndRemoval(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "ct-")
	if err != nil {
		t.Fatal(err)
	}
	defer colabpages.RemoveAll(root)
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

func templateAssets(t *testing.T) fstest.MapFS {
	t.Helper()
	files := fstest.MapFS{}
	for _, tpl := range colabschema.BuiltInTemplates() {
		name := "templates/" + tpl.Name + ".html"
		data, err := builtInTemplateFiles.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		files[name] = &fstest.MapFile{Data: data}
	}
	const guide = "skills/tmt-colab/references/page-style.md"
	data, err := os.ReadFile("../../../extensions/tmt-colab/" + guide)
	if err != nil {
		t.Fatal(err)
	}
	files[guide] = &fstest.MapFile{Data: data}
	return files
}

func TestTemplateShowBuiltIns(t *testing.T) {
	c, run := testLocalCommand(t)
	files := templateAssets(t)
	c.app = files
	for _, name := range []string{"starter", "report", "review", "compare", "board", "gallery"} {
		source, err := c.builtInSource(name)
		if err != nil || !strings.Contains(source, "@layer tmt-starter") || strings.Contains(source, "{{") || strings.Contains(source, "max-width: 1280px") || strings.Contains(source, "<!-- Examples to copy") {
			t.Fatal(name, err)
		}
		row := run("template", "show", name)
		rules := row["rules"].([]any)
		if row["name"] != name || row["source"] != "builtIn" || row["default"] != (name == "starter") || len(rules) == 0 || !strings.HasPrefix(rules[0].(string), "layout: ") || row["id"] != nil || row["lastUpdateAtMs"] != nil {
			t.Fatal(row)
		}
		if !strings.Contains(string(files["templates/"+name+".html"].Data), "{{uuid:") && row["revision"] != fmt.Sprintf("v1:%x", sha256.Sum256([]byte(source))) {
			t.Fatal("wrong source hash", name)
		}
	}
	if entries, err := os.ReadDir(c.root); err != nil || len(entries) != 0 {
		t.Fatal("inspection created state", entries, err)
	}
	files["templates/starter.html"].Data = []byte("{{uuid:first}} {{uuid:second}} {{uuid:first}}")
	a, err := c.builtInSource("starter")
	b, e := c.builtInSource("starter")
	ids := strings.Fields(a)
	if err != nil || e != nil || len(ids) != 3 || !colabmodel.ValidGeneratedID(ids[0]) || ids[0] != ids[2] || ids[1] == ids[0] || a == b {
		t.Fatal(a, b, err, e)
	}
}

func TestTemplateShowSaved(t *testing.T) {
	c, run := testLocalCommand(t)
	source := "<!-- Keep\n this --><p>Weekly</p><!-- --><!-- Next -->"
	c.stdin = strings.NewReader(source)
	id := run("page", "create", "--html", "--layout", "column", "--reason", "Planning", "--file", "-", "--title", "Notes", "--no-open")["pageId"].(string)
	run("template", "save", id, "--name", "weekly")
	run("template", "default", "weekly")
	got := run("template", "show", id[:8])
	if got["id"] != id || got["default"] != true || got["source"] != "space" || got["summary"] != "Notes" || got["revision"] != fmt.Sprintf("v1:%x", sha256.Sum256([]byte(source))) || !reflect.DeepEqual(got["rules"], []any{"Keep this", "Next"}) || got["lastUpdateAtMs"] == nil {
		t.Fatal(got)
	}
	run("page", "patch", id, "--find", "Next", "--replace", "Updated")
	changed := run("template", "show", "weekly")
	if changed["revision"] == got["revision"] || changed["rules"].([]any)[1] != "Updated" {
		t.Fatal(changed)
	}
}

func TestCreateFromTemplate(t *testing.T) {
	c, run := testLocalCommand(t)
	c.app = templateAssets(t)
	const agent = "10000000-0000-4000-8000-000000000777"
	base := []string{"page", "create", "--title", "Copy", "--html", "--reason", "Weekly", "--no-open"}
	first := run(append(base, "--creator", agent)...)
	if first["template"] != "starter" || first["templateDefault"] != true || first["layout"] != "column" {
		t.Fatal(first)
	}
	id := first["pageId"].(string)
	original := run("page", "read", id)
	mark, _ := original["fromTemplate"].(object)
	qs, _ := original["questions"].([]any)
	if mark["name"] != "starter" || len(qs) == 0 || !strings.Contains(original["source"].(string), agent) {
		t.Fatal(mark, qs)
	}
	run("template", "save", id, "--name", "weekly")
	run("template", "default", "weekly")
	for _, tpl := range colabschema.BuiltInTemplates() {
		got := run(append(base, "--template", tpl.Name)...)
		if got["template"] != tpl.Name || got["layout"] != tpl.Layout || got["templateDefault"] != nil {
			t.Fatal(got)
		}
	}
	serveLocalCommand(t, c)
	for _, args := range [][]string{nil, {"--template", id[:8]}} {
		got := run(append(base, args...)...)
		read := run("page", "read", got["pageId"].(string))
		from, _ := read["fromTemplate"].(object)
		entries, _ := read["questions"].([]any)
		if got["template"] != "weekly" || from["revision"] != page.TemplateRevision(original["source"].(string)) || read["template"] != nil || strings.Contains(read["source"].(string), agent) || len(entries) != len(qs) {
			t.Fatal(from, entries)
		}
		for i, v := range entries {
			q := v.(object)
			if q["id"] != qs[i].(object)["id"] || q["agent"] != nil || q["state"] != "open" {
				t.Fatal(q)
			}
		}
	}
}

func TestTemplateOwnerRechecksCopy(t *testing.T) {
	c, run := testLocalCommand(t)
	c.app = templateAssets(t)
	id := run("page", "create", "--html", "--title", "Report", "--reason", "Test", "--template", "report", "--no-open")["pageId"].(string)
	run("template", "save", id, "--name", "mine")
	for _, name := range []string{"starter", "mine"} {
		req := serve.Create{Page: newID(), Title: "Copy"}
		if err := c.startTemplate(t.Context(), &req, name); err != nil {
			t.Fatal(err)
		}
		req.Source += "<!-- changed -->"
		if _, err := c.commitCreation(t.Context(), req, serve.Door{}); err == nil {
			t.Fatal("accepted changed source", name)
		}
		if _, err := c.pageID(t.Context(), req.Page); err == nil {
			t.Fatal("copy survived refusal")
		}
	}
	for _, args := range [][]string{{"--template", "starter"}, {"--html", "--reason", "Test", "--template", "starter", "--layout", "column"}, {"--html", "--reason", "Test", "--template", "starter", "--file", "-"}} {
		if err := c.local(t.Context(), append([]string{"page", "create", "--title", "Invalid"}, args...)); err == nil {
			t.Fatal(args)
		}
	}
}

func TestEmbeddedTemplatesMatchCatalog(t *testing.T) {
	files, err := builtInTemplateFiles.ReadDir("templates")
	if err != nil {
		t.Fatal(err)
	}
	catalog := colabschema.BuiltInTemplates()
	if len(files) != len(catalog) {
		t.Fatalf("embedded %d templates for %d catalog entries", len(files), len(catalog))
	}
	for _, entry := range catalog {
		name := "templates/" + entry.Name + ".html"
		html, err := fs.ReadFile(commandAssets{fstest.MapFS{}}, name)
		if err != nil {
			t.Fatal(err)
		}
		if len(bytes.TrimSpace(html)) == 0 {
			t.Errorf("%s is empty", name)
		}
	}
}
