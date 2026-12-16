package colabcmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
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

func TestPageCreateJoinsOneProjectAndListFilters(t *testing.T) {
	c, run := testLocalCommand(t)
	in := run("page", "create", "--title", "In", "--project", "Atlas Launch", "--no-open")["pageId"].(string)
	run("page", "create", "--title", "Out", "--no-open")
	for _, bad := range []string{" Atlas", "a  b", "tab\tname", strings.Repeat("x", 33)} {
		if err := c.local(t.Context(), []string{"page", "create", "--title", "Bad", "--project", bad, "--no-open"}); err == nil {
			t.Fatalf("accepted project %q", bad)
		}
	}
	if got := run("project", "set", "Atlas Launch", "--repo", "example/project"); got["repo"] != "example/project" {
		t.Fatal(got)
	}
	for _, bad := range []string{"-bad/repo", "a/..", "owner", "a/b/c", "a/repo?x"} {
		if err := c.local(t.Context(), []string{"project", "set", "Atlas Launch", "--repo", bad}); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	if got := run("project", "set", "Atlas Launch", "--clear-repo"); got["repo"] != nil {
		t.Fatal(got)
	}
	all := run("ls")
	if projects, _ := all["projects"].([]any); len(projects) != 1 || projects[0] != "Atlas Launch" {
		t.Fatal("space projects", all["projects"])
	}
	rows := run("ls", "--project", "Atlas Launch")["pages"].([]any)
	if len(rows) != 1 || rows[0].(object)["pageId"] != in {
		t.Fatal("project filter", rows)
	}
	if got := rows[0].(object)["projects"].([]any); len(got) != 1 || got[0] != "Atlas Launch" {
		t.Fatal("page projects", got)
	}
	if err := c.local(t.Context(), []string{"ls", "--project", "Nope"}); err == nil || err.Error() != "COLAB_PROJECT_NOT_FOUND" {
		t.Fatal("unknown project", err)
	}
}

func TestPageReadLegacyNeedsAConvertedPage(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Blocks", "--no-open")["pageId"].(string)
	if err := c.local(t.Context(), []string{"page", "read", id, "--legacy"}); err == nil {
		t.Fatal("read legacy source of a page never converted")
	}
	if got := run("page", "read", id)["pageId"]; got != id {
		t.Fatal(got)
	}
	c.stdin = strings.NewReader("<p>Old page</p>")
	html := run("page", "create", "--html", "--reason", "Legacy", "--layout", "column", "--title", "Old", "--file", "-", "--no-open")["pageId"].(string)
	run("page", "convert", html, "--yes")
	if got := run("page", "read", html, "--legacy")["source"]; got != "<p>Old page</p>" {
		t.Fatalf("legacy source %q", got)
	}
}

func TestDashboardSuggestsAReadingAtTheReadRevision(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("dashboard", "create", "--title", "Reading list")["pageId"].(string)
	revision := run("dashboard", "read", id)["revision"].(string)
	body := `{"itemId":"20000000-0000-4000-8000-000000000501","pageId":"30000000-0000-4000-8000-000000000001","readingId":"10000000-0000-4000-8000-000000000501","note":"Before Friday"}`
	c.stdin = strings.NewReader(body)
	if out := run("dashboard", "reading-suggest", id, "--expected-revision", revision, "--file", "-"); out["changed"] != true {
		t.Fatal(out)
	}
	shell := run("dashboard", "read", id)["shell"].(object)
	item := shell["items"].(object)["20000000-0000-4000-8000-000000000501"].(object)
	if item["kind"] != "reading" || item["note"] != "Before Friday" || len(shell["order"].([]any)) != 1 {
		t.Fatal(shell)
	}
	c.stdin = strings.NewReader(body)
	if err := c.local(t.Context(), []string{"dashboard", "reading-suggest", id, "--expected-revision", revision, "--file", "-"}); err == nil {
		t.Fatal("applied at a stale revision")
	}
	fresh := run("dashboard", "read", id)["revision"].(string)
	run("dashboard", "summary-clear", id, "--expected-revision", fresh)
}

func TestDeleteNeedsConfirmationAndRemovesThePage(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Gone", "--no-open")["pageId"].(string)
	if err := c.local(t.Context(), []string{"delete", id}); err == nil || err.Error() != "COLAB_CONFIRMATION_REQUIRED" {
		t.Fatal(err)
	}
	out := run("delete", id, "--yes")
	if out["pageId"] != id || out["membershipHead"] == nil || out["storage"] != "pending" {
		t.Fatal(out)
	}
	c.json = false
	c.out.(*bytes.Buffer).Reset()
	if err := c.local(t.Context(), []string{"delete", id, "--yes", "--operation-id", out["operationId"].(string), "--expected-revision", out["expectedRevision"].(string)}); err != nil || !strings.Contains(c.out.(*bytes.Buffer).String(), "File data will be freed when Remote reconnects.") {
		t.Fatal("human delete", err, c.out)
	}
	c.json = true
	// The same delete again answers its recorded head and the file data state.
	again := run("delete", id, "--yes", "--operation-id", out["operationId"].(string), "--expected-revision", out["expectedRevision"].(string))
	if again["pageId"] != id || again["storage"] != "pending" || fmt.Sprint(again["membershipHead"]) != fmt.Sprint(out["membershipHead"]) {
		t.Fatal("repeated delete", again, out)
	}
	for _, row := range run("ls", "--archived")["pages"].([]any) {
		if p := row.(object); p["pageId"] == id && p["deleted"] != true && p["archived"] != true {
			t.Fatal("still listed as live", p)
		}
	}
	if err := c.local(t.Context(), []string{"attachment", "read", id, "--output", t.TempDir()}); !errors.Is(err, errInputInvalid) {
		t.Fatal("read without an attachment", err)
	}
	for _, short := range []string{"abcdef0", "zzzzzzzz"} {
		if err := c.local(t.Context(), []string{"attachment", "read", id, short, "--output", t.TempDir()}); !errors.Is(err, errInputInvalid) {
			t.Fatal("malformed attachment ID", short, err)
		}
	}
	// A deleted page is named as deleted, not as unknown.
	for _, args := range [][]string{{"export", id, "--dir", t.TempDir()}, {"attachment", "read", id, "abcdef01", "--output", t.TempDir()}} {
		if err := c.local(t.Context(), args); err == nil || err.Error() != "COLAB_PAGE_DELETED" {
			t.Fatal(args, err)
		}
	}
}

func TestAgentHookOnlyMarksIdentityOrRoomChanges(t *testing.T) {
	var out bytes.Buffer
	if status := Run([]string{"__tmt-hooks", "1", "capabilities"}, strings.NewReader(""), &out, &out, nil); status != 0 || out.String() != "TMT-HOOKS/1\nlifecycle_observations_v1\n" {
		t.Fatal(status, out.String())
	}
	for input, want := range map[string]int{`{"version":1,"events":[{"kind":"message.saved"}]}`: 0, `{"version":1,"events":null}`: 2, `{"version":2,"events":[]}`: 2, strings.Repeat(" ", 65537): 2} {
		out.Reset()
		if status := Run([]string{"__tmt-hooks", "1", "observe"}, strings.NewReader(input), &out, &out, nil); status != want || out.Len() != 0 {
			t.Fatal(status, want, out.String())
		}
	}
}
