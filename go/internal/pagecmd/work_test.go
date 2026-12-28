package pagecmd

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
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
	parent := run("create", "--title", "Parent", "--no-open")["pageId"].(string)
	created := run("subpage", "create", parent[:8], "--title", "Child")
	child, _ := created["childPage"].(string)
	if created["changed"] != true || created["title"] != "Child" || created["pageId"] != parent || child == "" {
		t.Fatal("create receipt", created)
	}
	if got := children(parent); len(got) != 1 || got[0] != child {
		t.Fatal("child not listed", got)
	}
	html := run("subpage", "create", child, "--title", `A <b> & "c"`, "--html")["childPage"].(string)
	if source := run("read", html)["source"]; source != "<h1>A &lt;b&gt; &amp; &quot;c&quot;</h1>\n" {
		t.Fatalf("html source %q", source)
	}
	// One parent per page, and no loop.
	other := run("create", "--title", "Other", "--no-open")["pageId"].(string)
	for _, args := range [][]string{{"subpage", "attach", other, child}, {"subpage", "attach", html, parent}, {"subpage", "attach", parent, parent}} {
		before := run("read", args[2])["revision"]
		if _, err := call(args...); !errors.Is(err, serve.ErrLinkRefused) {
			t.Fatal(args, err)
		}
		if after := run("read", args[2])["revision"]; after != before {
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

func TestListStateAndExpiry(t *testing.T) {
	c, run := testLocalCommand(t)
	setting := func(args ...string) any {
		t.Helper()
		buf := c.out.(*bytes.Buffer)
		buf.Reset()
		if err := c.settings(t.Context(), args); err != nil {
			t.Fatal(err)
		}
		var value object
		if err := json.Unmarshal(buf.Bytes(), &value); err != nil {
			t.Fatal(err)
		}
		return value["pageExpiryDays"]
	}
	if setting("page-expiry") != float64(180) {
		t.Fatal("missing default")
	}
	if _, err := os.Stat(c.root + "/colab"); !os.IsNotExist(err) {
		t.Fatal("read created state", err)
	}
	for _, args := range [][]string{{"agent-pages"}, {"open", "yes"}, {"page-expiry", "0"}, {"page-expiry", "3651"}, {"page-expiry", "+1"}, {"bogus", "off"}} {
		if err := c.settings(t.Context(), args); !errors.Is(err, errInputInvalid) {
			t.Fatal(args, err)
		}
	}
	create := func(title string) string {
		return run("create", "--title", title, "--project", "Plan", "--no-open")["pageId"].(string)
	}
	a, b, d := create("First"), create("Second"), create("Third")
	run("state", b, "in-progress")
	run("state", d, "done")
	for state, id := range map[string]string{"todo": a, "in-progress": b, "done": d} {
		out := run("list", "--project=Plan", "--state", state, "--work")
		rows := out["pages"].([]any)
		if len(rows) != 1 || rows[0].(object)["pageId"] != id || rows[0].(object)["state"] != state || len(out["stateUnavailable"].([]any)) != 0 {
			t.Fatal(out)
		}
	}
	for _, args := range [][]string{{"ls", "--state", "open"}, {"ls", "--expiring", "--expiring"}, {"ls", "--state=done", "--state", "todo"}} {
		if err := c.local(t.Context(), args); !errors.Is(err, errInputInvalid) {
			t.Fatal(args, err)
		}
	}
	expiring := func() []any { return run("ls", "--expiring", "--archived")["pages"].([]any) }
	if len(expiring()) != 0 {
		t.Fatal("default expires within a week")
	}
	setting("page-expiry", "7")
	if setting("page-expiry") != float64(7) || len(expiring()) != 3 {
		t.Fatal("seven-day setting ignored")
	}
	retain := func(id string, days any) {
		raw, err := json.Marshal(object{"pageId": id, "days": days})
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = serve.Manage(t.Context(), c.root, c.exe, serve.Management{ID: newID(), Page: id, Operation: "retention.set", Payload: base64.RawURLEncoding.EncodeToString(raw)})
		if err != nil {
			t.Fatal(err)
		}
	}
	retain(a, nil)
	retain(b, 1)
	run("archive", d, "--yes")
	if got := run("ls", "--archived", "--state=done"); fmt.Sprint(got["stateUnavailable"]) != fmt.Sprint([]string{d}) || len(got["pages"].([]any)) != 0 {
		t.Fatal(got)
	}
	for _, settingValue := range []string{"7", "off", "default"} {
		setting("page-expiry", settingValue)
		rows := expiring()
		if len(rows) != 1 {
			t.Fatal(settingValue, rows)
		}
		row := rows[0].(object)
		if row["pageId"] != b || row["archiveAfterDays"] != float64(1) || row["archiveAtMs"].(float64)-row["lastActivityAtMs"].(float64) != dayMS {
			t.Fatal(row)
		}
	}
}

func TestArchiveDeadline(t *testing.T) {
	days, active := uint64(7), int64(123)
	p := spacestore.CatalogPage{Activity: &active}
	r := listRow(p, &days)
	if !r.expiring(active+7*dayMS) || r.expiring(active+7*dayMS-1) || !r.expiring(active+9*dayMS) {
		t.Fatal(r)
	}
	huge := uint64(pagemodel.MaxTimestamp)
	for _, p := range []spacestore.CatalogPage{{}, {Activity: &active, Archived: true}, {Activity: &active, RetentionSet: true}, {Activity: &active, RetentionSet: true, Retention: &huge}} {
		if r := listRow(p, &days); r.Due != nil {
			t.Fatal(r)
		}
	}
}

func TestListHidesArchivedPagesAndSummarizesWork(t *testing.T) {
	_, run := testLocalCommand(t)
	kept := run("create", "--title", "Kept", "--no-open")["pageId"].(string)
	gone := run("create", "--title", "Gone", "--no-open")["pageId"].(string)
	run("icon", kept, "🚀")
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
	if rows := ids("ls", "--archived"); len(rows) != 2 || rows[gone]["archived"] != true || fmt.Sprint(rows[gone]["warnings"]) != "[title-unavailable]" {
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
	in := run("create", "--title", "In", "--project", "Atlas Launch", "--no-open")["pageId"].(string)
	run("create", "--title", "Out", "--no-open")
	for _, bad := range []string{" Atlas", "a  b", "tab\tname", strings.Repeat("x", 33)} {
		if err := c.local(t.Context(), []string{"create", "--title", "Bad", "--project", bad, "--no-open"}); err == nil {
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
	id := run("create", "--title", "Blocks", "--no-open")["pageId"].(string)
	if err := c.local(t.Context(), []string{"read", id, "--legacy"}); err == nil {
		t.Fatal("read legacy source of a page never converted")
	}
	if got := run("read", id)["pageId"]; got != id {
		t.Fatal(got)
	}
	c.stdin = strings.NewReader("<p>Old page</p>")
	html := run("create", "--html", "--reason", "Legacy", "--layout", "column", "--title", "Old", "--file", "-", "--no-open")["pageId"].(string)
	run("convert", html, "--yes")
	if got := run("read", html, "--legacy")["source"]; got != "<p>Old page</p>" {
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
	id := run("create", "--title", "Gone", "--no-open")["pageId"].(string)
	unconfirmed := []string{"delete", id}
	if err := c.local(t.Context(), unconfirmed); err == nil {
		t.Fatal("deleted without --yes")
	} else if code, text := c.refusal(unconfirmed, err); code != "COLAB_CONFIRMATION_REQUIRED" || !strings.Contains(text, "tmt page delete "+id+" --yes") {
		t.Fatal(code, text)
	}
	// A person at a terminal gets the question instead, and no is an answer.
	var asked string
	answer := false
	c.ask = func(question string) (bool, error) {
		asked = question
		return answer, nil
	}
	if err := c.local(t.Context(), unconfirmed); err != nil || !strings.Contains(asked, `Delete page "Gone" for good`) {
		t.Fatal(asked, err)
	}
	if got := run("ls", "--deleted")["deleted"].([]any); len(got) != 0 {
		t.Fatal(got)
	}
	second := run("create", "--title", "Second", "--no-open")["pageId"].(string)
	answer = true
	if out := run("delete", second); out["pageId"] != second {
		t.Fatal(out)
	}
	if got := run("ls", "--deleted")["deleted"].([]any); len(got) != 1 {
		t.Fatal(got)
	}
	c.ask = nil
	out := run("delete", id, "--yes")
	if out["pageId"] != id || out["membershipHead"] == nil || out["storage"] != "pending" {
		t.Fatal(out)
	}
	list := run("ls", "--deleted")
	rows := list["deleted"].([]any)
	rows = slices.DeleteFunc(slices.Clone(rows), func(row any) bool { return row.(object)["pageId"] == second })
	if len(rows) != 1 || len(list["spaceId"].(string)) == 0 || fmt.Sprint(list["membershipHead"]) != fmt.Sprint(out["membershipHead"]) {
		t.Fatal(list, out)
	}
	row := rows[0].(object)
	by := row["by"].(object)
	if len(row) != 4 || row["pageId"] != id || row["revision"] != out["membershipHead"].(object)["revision"] || row["deletedAt"].(float64) <= 0 || by["kind"] != "cli" || by["id"] != nil || len(by) != 2 {
		t.Fatal(row)
	}
	c.core = filepath.Join(t.TempDir(), "fixture-core")
	if err := os.WriteFile(c.core, []byte(`#!/bin/sh
echo '{"identity":{"name":"second-caller"}}'
`), 0700); err != nil {
		t.Fatal(err)
	}
	c.json = false
	if err := c.local(t.Context(), []string{"ls", "--deleted"}); !errors.Is(err, errInputInvalid) {
		t.Fatal("missing JSON", err)
	}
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
	if got := run("ls", "--deleted", "--after", row["revision"].(string))["deleted"].([]any); len(got) != 0 {
		t.Fatal(got)
	}
	if err := c.local(t.Context(), []string{"ls", "--deleted", "--after", "x"}); !errors.Is(err, errInputInvalid) {
		t.Fatal(err)
	}
	if got := run("list", "--deleted"); fmt.Sprint(got) != fmt.Sprint(list) {
		t.Fatal("replay changed audit", got)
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

func TestSummarySetRequiresBothLines(t *testing.T) {
	c, run := testLocalCommand(t)
	page := run("create", "--title", "Plan", "--no-open")["pageId"].(string)
	a, b := strings.Repeat("é", 24), strings.Repeat("界", 60)
	saved := run("summary", "set", page, "--line1", a, "--line2", b)
	for _, args := range [][]string{{"--line1", "New"}, {"--line2", "New"}, {"--line1", a + "x", "--line2", b}, {"--line1", a, "--line2", b + "x"}} {
		if err := c.local(t.Context(), append([]string{"summary", "set", page}, args...)); !errors.Is(err, errInputInvalid) {
			t.Fatal(args, err)
		}
	}
	got := run("subpage", "ls", page)
	summary := got["summary"].(object)
	if got["revision"] != saved["revision"] || summary["line1"] != a || summary["line2"] != b {
		t.Fatal(got)
	}
	run("summary", "set", page, "--line1", a, "--line2=")
	if got := run("subpage", "ls", page)["summary"].(object); got["line2"] != "" || got["line1"] != a {
		t.Fatal(got)
	}
}

func TestWorkOrderOfflineAndServing(t *testing.T) {
	c, run := testLocalCommand(t)
	create := func(title string) string {
		return run("create", "--title", title, "--project", "Launch", "--no-open")["pageId"].(string)
	}
	one, two := create("First"), create("Second")
	show := func() object { return run("work", "order", "show", "Launch") }
	move := func(args ...string) object {
		return run(append([]string{"work", "order", "move", "Launch"}, args...)...)
	}
	check := func(got object, rev int, want ...string) {
		t.Helper()
		if got["revision"] != float64(rev) || fmt.Sprint(got["items"]) != fmt.Sprint(want) {
			t.Fatal(got, want)
		}
	}
	check(show(), 0)
	check(move(one, "--revision", "0", "--last"), 1, one)
	listed := show()
	detail := listed["itemDetails"].([]any)[0].(object)
	if detail["id"] != one || detail["title"] != "First" || detail["number"] == "" {
		t.Fatal(detail)
	}
	num := detail["number"].(string)
	if unchanged := move(num, "--last", "--revision=1"); unchanged["changed"] != false {
		t.Fatal(unchanged)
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
	check(move(two, "--before", num, "--revision", "1"), 2, two, one)
	check(show(), 2, two, one)
	var conflict *orderConflict
	err = c.local(t.Context(), []string{"work", "order", "move", "Launch", one, "--unrank", "--revision", "1"})
	if !errors.As(err, &conflict) || conflict.current.Revision != 2 || fmt.Sprint(conflict.current.Items) != fmt.Sprint([]string{two, one}) {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"show", "Missing"}, {"move", "Launch", "NOPE-1", "--revision", "2", "--last"}, {"move", "Launch", one, "--revision", "2", "--last", "--unrank"}, {"move", "Launch", one, "--last"}} {
		if err := c.local(t.Context(), append([]string{"work", "order"}, args...)); err == nil {
			t.Fatal(args)
		}
	}
	check(show(), 2, two, one)
	check(move(two, "--unrank", "--revision", "2"), 3, one)
	check(move(two, "--last", "--revision", "3"), 4, one, two)
	run("archive", one, "--yes")
	check(show(), 4, two)
	check(move(two, "--last", "--revision", "4"), 5, two)
	run("unarchive", one, "--yes")
	check(show(), 5, two)
}

func TestWorkOrderNumberedTodo(t *testing.T) {
	c, run := testLocalCommand(t)
	ctx := t.Context()
	id := run("create", "--title", "Plan", "--project", "Launch", "--no-open")["pageId"].(string)
	block := run("block", "insert", id, "--type", "todo", "--text", "Pack")["blockIds"].([]any)[0].(string)
	item := id + ":" + block
	// As in the browser, issue a number when displaying the todo.
	func() {
		key, err := spacestore.OpenKeyring(c.root)
		if err != nil {
			t.Fatal(err)
		}
		defer key.Close()
		db, err := spacestore.Open(ctx, c.root, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		catalog, err := db.Catalog(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.RecordDisplay(ctx, catalog.Pages[0], "Plan", []string{block}); err != nil {
			t.Fatal(err)
		}
	}()
	run("work", "order", "move", "Launch", id, "--last", "--revision", "0")
	run("work", "order", "move", "Launch", item, "--last", "--revision", "1")
	show := func() []any { return run("work", "order", "show", "Launch")["itemDetails"].([]any) }
	detail := show()[1].(object)
	if detail["title"] != "Pack" || detail["id"] != item {
		t.Fatal(detail)
	}
	run("work", "order", "move", "Launch", detail["number"].(string), "--before", id, "--revision", "2")
	if got := show()[0].(object); got["id"] != item {
		t.Fatal(got)
	}
	run("block", "props", id, block, "--set", "checked=true")
	if got := show(); len(got) != 0 {
		t.Fatal(got)
	}
	run("block", "props", id, block, "--set", "checked=false")
	if got := show(); len(got) != 2 || got[0].(object)["id"] != item {
		t.Fatal(got)
	}
}

// The list with --work has the orders that `work order show` has, whatever the
// filter leaves out of its pages. The plain list has none (#9686).
func TestListWithWorkHasTheProjectOrders(t *testing.T) {
	_, run := testLocalCommand(t)
	has := func(out object, field string) bool { _, ok := out[field]; return ok }
	if got := run("ls", "--work"); fmt.Sprint(got["projectOrders"], got["projectOrdersOmitted"]) != "map[] []" {
		t.Fatal("a new space", got)
	}
	if got := run("ls"); has(got, "projectOrders") || has(got, "projectOrdersOmitted") {
		t.Fatal("the plain list of a new space", got)
	}
	create := func(title, project string) string {
		return run("create", "--title", title, "--project", project, "--no-open")["pageId"].(string)
	}
	one, two, other := create("First", "Launch"), create("Second", "Launch"), create("Third", "Notes")
	for i, id := range []string{two, one} {
		run("work", "order", "move", "Launch", id, "--last", "--revision", fmt.Sprint(i))
	}
	run("work", "order", "move", "Notes", other, "--last", "--revision", "0")
	run("state", one, "done")
	check := func(launch string) {
		t.Helper()
		for _, filter := range [][]string{nil, {"--project", "Notes"}, {"--state", "done"}, {"--expiring"}} {
			got := run(append([]string{"ls", "--work"}, filter...)...)
			orders := got["projectOrders"].(object)
			for _, name := range []string{"Launch", "Notes"} {
				shown := run("work", "order", "show", name)
				if order := orders[name].(object); fmt.Sprint(order["items"], order["revision"]) != fmt.Sprint(shown["items"], shown["revision"]) {
					t.Fatal(filter, name, order, shown)
				}
			}
			if got := fmt.Sprint(orders["Launch"].(object)["items"]); got != launch || fmt.Sprint(orders["Notes"].(object)["items"]) != fmt.Sprint([]string{other}) {
				t.Fatal(filter, orders)
			}
			if fmt.Sprint(got["projectOrdersOmitted"]) != "[]" {
				t.Fatal(filter, got)
			}
			for _, row := range got["pages"].([]any) {
				if id := row.(object)["pageId"]; filter != nil && filter[0] == "--project" && id != other || filter != nil && filter[0] == "--state" && id != one {
					t.Fatal("a page that the filter leaves out", filter, id)
				}
			}
		}
	}
	check(fmt.Sprint([]string{two, one}))
	todo := run("block", "insert", two, "--type", "todo", "--text", "Pack")["blockIds"].([]any)[0].(string)
	run("block", "props", two, todo, "--set", "checked=true")
	check(fmt.Sprint([]string{one}))
	run("archive", one, "--yes")
	check("[]")
	for _, args := range [][]string{{"ls"}, {"ls", "--project", "Launch"}} {
		if got := run(args...); has(got, "projectOrders") || has(got, "projectOrdersOmitted") || has(got, "projectPrefixes") {
			t.Fatal(args, got)
		}
	}
}

func TestDeletedListSignedOrderAndCaller(t *testing.T) {
	c, run := testLocalCommand(t)
	for _, flag := range []string{"--deleted", "--state", "--expiring", "--archived", "--work", "--project"} {
		if err := c.local(t.Context(), []string{"ls", flag, "--deleted"}); !errors.Is(err, errInputInvalid) {
			t.Fatal(flag, err)
		}
	}
	a := run("create", "--title", "First", "--no-open")["pageId"].(string)
	b := run("create", "--title", "Second", "--no-open")["pageId"].(string)
	if a < b {
		a, b = b, a
	}
	c.core = filepath.Join(t.TempDir(), "fixture-core")
	if err := os.WriteFile(c.core, []byte(`#!/bin/sh
echo '{"identity":{"name":"editor"}}'
`), 0700); err != nil {
		t.Fatal(err)
	}
	first := run("delete", a, "--yes")
	second := run("delete", b, "--yes")
	rows := run("ls", "--deleted")["deleted"].([]any)
	if len(rows) != 2 {
		t.Fatal(rows)
	}
	for i, receipt := range []object{first, second} {
		row := rows[i].(object)
		if row["pageId"] != receipt["pageId"] || row["revision"] != receipt["membershipHead"].(object)["revision"] || row["by"].(object)["id"] != "editor" {
			t.Fatal(row, receipt)
		}
	}
}

func TestPagePinsOrderAndLifecycle(t *testing.T) {
	c, run := testLocalCommand(t)
	a := run("create", "--title", "A", "--no-open")["pageId"].(string)
	b := run("create", "--title", "B", "--no-open")["pageId"].(string)
	before := run("ls")
	if got := run("pin", a[:8]); len(got) != 4 || got["spaceId"] != before["spaceId"] || got["pageId"] != a || got["pinned"] != true || got["changed"] != true {
		t.Fatal(got)
	}
	run("pin", b)
	if got := run("pin", a); got["changed"] != false {
		t.Fatal(got)
	}
	check := func(want ...string) {
		t.Helper()
		list := run("ls")
		var pins []string
		for i, value := range list["pages"].([]any) {
			p := value.(object)
			if p["pinned"] == true {
				if i != len(pins) {
					t.Fatal(list)
				}
				pins = append(pins, p["pageId"].(string))
			}
		}
		if !slices.Equal(pins, want) {
			t.Fatal(pins, want)
		}
	}
	check(a, b)
	if after := run("ls"); after["revision"] != before["revision"] || after["revision"] == nil {
		t.Fatal(after)
	}
	if got := run("unpin", a); got["changed"] != true || got["pinned"] != false {
		t.Fatal(got)
	}
	check(b)
	run("pin", a)
	check(b, a)
	run("archive", b)
	check(a)
	if err := c.local(t.Context(), []string{"pin", b}); err == nil || err.Error() != "COLAB_PAGE_ARCHIVED" {
		t.Fatal(err)
	}
	if got := run("unpin", b); got["changed"] != false {
		t.Fatal(got)
	}
	run("unarchive", b)
	check(a)
	run("delete", a, "--yes")
	check()
	if err := c.local(t.Context(), []string{"pin", a}); err == nil || err.Error() != "COLAB_PAGE_DELETED" {
		t.Fatal(err)
	}
	c.json = false
	c.out.(*bytes.Buffer).Reset()
	if err := c.local(t.Context(), []string{"pin", b}); err != nil || !strings.Contains(c.out.(*bytes.Buffer).String(), "status  pinned") {
		t.Fatal(err, c.out)
	}
}

func TestPagePinLimitKeepsTheFirstTwenty(t *testing.T) {
	c, run := testLocalCommand(t)
	var ids []string
	for i := 0; i < 21; i++ {
		id := run("create", "--title", fmt.Sprint("Page ", i), "--no-open")["pageId"].(string)
		ids = append(ids, id)
		if i < 20 {
			run("pin", id)
		}
	}
	if err := c.local(t.Context(), []string{"pin", ids[20]}); !errors.Is(err, spacestore.ErrCapacity) {
		t.Fatal(err)
	}
	if got := run("pin", ids[0]); got["changed"] != false {
		t.Fatal(got)
	}
	for i, value := range run("ls")["pages"].([]any) {
		row := value.(object)
		if row["pageId"] != ids[i] || (row["pinned"] == true) != (i < 20) {
			t.Fatal(i, row)
		}
	}
	run("unpin", ids[0])
	if got := run("pin", ids[20]); got["changed"] != true {
		t.Fatal(got)
	}
}
