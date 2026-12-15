package colabcmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
)

func TestSubpageCreateAttachAndSummary(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	c := command{root: t.TempDir(), exe: exe, core: "/nonexistent/tmt", out: &buf, json: true, stdin: strings.NewReader("")}
	call := func(args ...string) (object, error) {
		buf.Reset()
		if err := c.local(t.Context(), args); err != nil {
			return nil, err
		}
		var out object
		return out, json.Unmarshal(buf.Bytes(), &out)
	}
	run := func(args ...string) object {
		t.Helper()
		out, err := call(args...)
		if err != nil {
			t.Fatal(args, err)
		}
		return out
	}
	children := func(id string) []string {
		t.Helper()
		var ids []string
		for _, row := range run("subpage", "ls", id)["subpages"].([]any) {
			ids = append(ids, row.(object)["pageId"].(string))
		}
		return ids
	}
	parent := run("page", "create", "--title", "Parent", "--no-open")["pageId"].(string)
	created := run("subpage", "create", parent[:8], "--title", "Child")
	child, _ := created["childPage"].(string)
	if created["changed"] != true || created["title"] != "Child" || created["pageId"] != parent || child == "" {
		t.Fatal("create receipt", created)
	}
	if got := children(parent); len(got) != 1 || got[0] != child {
		t.Fatal("child not listed", got)
	}
	html := run("subpage", "create", child, "--title", `A <b> & "c"`, "--html")["childPage"].(string)
	if source := run("page", "read", html)["source"]; source != "<h1>A &lt;b&gt; &amp; &quot;c&quot;</h1>\n" {
		t.Fatalf("html source %q", source)
	}
	// One parent per page, and no loop.
	other := run("page", "create", "--title", "Other", "--no-open")["pageId"].(string)
	for _, args := range [][]string{{"subpage", "attach", other, child}, {"subpage", "attach", html, parent}, {"subpage", "attach", parent, parent}} {
		before := run("page", "read", args[2])["revision"]
		if _, err := call(args...); !errors.Is(err, serve.ErrLinkRefused) {
			t.Fatal(args, err)
		}
		if after := run("page", "read", args[2])["revision"]; after != before {
			t.Fatal("refused attach changed the page", args)
		}
	}
	run("subpage", "attach", parent, other, "--before", child)
	if got := children(parent); len(got) != 2 || got[0] != other || got[1] != child {
		t.Fatal("attach order", got)
	}
	run("subpage", "move", parent, other)
	run("subpage", "detach", parent, child)
	if got := children(parent); len(got) != 1 || got[0] != other {
		t.Fatal("move and detach", got)
	}
	run("subpage", "attach", other, child)
	set := run("summary", "set", parent, "--line1", "Release", "--line2", "Read first")
	if set["changed"] != true {
		t.Fatal("summary set", set)
	}
	if again := run("summary", "clear", parent); again["changed"] != true {
		t.Fatal("summary clear", again)
	}
	if _, err := call("subpage", "create", parent, "--title", "two\nlines"); err == nil {
		t.Fatal("multi-line title accepted")
	}
}

func TestListHidesArchivedPagesAndSummarizesWork(t *testing.T) {
	_, run := testLocalCommand(t)
	kept := run("page", "create", "--title", "Kept", "--no-open")["pageId"].(string)
	gone := run("page", "create", "--title", "Gone", "--no-open")["pageId"].(string)
	run("page", "icon", kept, "🚀")
	run("block", "insert", kept, "--type", "todo", "--text", "One")
	run("archive", gone, "--yes")
	ids := func(args ...string) map[string]object {
		rows := map[string]object{}
		for _, row := range run(args...)["pages"].([]any) {
			rows[row.(object)["pageId"].(string)] = row.(object)
		}
		return rows
	}
	if rows := ids("ls"); len(rows) != 1 || rows[kept] == nil {
		t.Fatal("default list", rows)
	}
	if rows := ids("ls", "--archived"); len(rows) != 2 || rows[gone]["archived"] != true {
		t.Fatal("archived list", rows)
	}
	summary, _ := ids("ls", "--work")[kept]["summary"].(object)
	count, _ := summary["todoCount"].(object)
	if summary["icon"] != "🚀" || count["total"] != float64(1) || count["done"] != float64(0) {
		t.Fatal("work summary", summary)
	}
}
