package colabcmd

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/extserve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/colabpages"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "__decoder" {
		os.Exit(Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, nil))
	}
	if filepath.Base(os.Args[0]) == "tmt-colab" {
		os.Exit(installedCommand())
	}
	// A person's shell, also when an agent runs the tests: an agent needs a lock.
	os.Unsetenv("TMT_AGENT")
	os.Exit(colabpages.Twice(m, func(m interface{ Run() int }) int { return clitest.RunGuarded(m, false) }))
}
func TestPageSourceAndRetainedTailLimits(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	c := command{root: t.TempDir(), exe: exe, core: "/nonexistent/tmt", out: &buf, json: true}
	call := func(input string, args ...string) error {
		buf.Reset()
		c.stdin = strings.NewReader(input)
		return c.local(t.Context(), args)
	}
	run := func(input string, args ...string) object {
		t.Helper()
		if err := call(input, args...); err != nil {
			t.Fatal(err)
		}
		var out object
		if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	create := []string{"page", "create", "--html", "--layout", "column", "--reason", "Review", "--title", "Limit", "--file", "-", "--no-open"}
	source := strings.Repeat("a", 2<<20)
	id := run(source, create...)["pageId"].(string)
	before := run("", "page", "read", id)
	// The page's recent changes would pass 4 MiB, so they are combined first.
	next := strings.Repeat("z", len(source))
	run(next, "page", "patch", id, "--lines", "1:1", "--range-sha256", fmt.Sprintf("%x", sha256.Sum256([]byte(source))), "--file", "-")
	after := run("", "page", "read", id)
	if after["source"] != next || before["revision"] == after["revision"] {
		t.Fatal("the edit is not on the page")
	}
	err = call(source+"x", create...)
	if !errors.Is(err, colabstore.ErrCapacity) || !strings.Contains(err.Error(), "2097153 bytes (2 MiB)") || !strings.Contains(err.Error(), "at most 2097152 bytes (2 MiB)") {
		t.Fatalf("source refusal: %v", err)
	}
	rows := run("", "ls")["pages"].([]any)
	if len(rows) != 1 {
		t.Fatal("oversized create added a page")
	}
	if row := rows[0].(object); row["title"] != "Limit" || row["pageId"] != id || row["revision"] != after["revision"] {
		t.Fatal("list lost the unchanged page title or revision", row)
	}
}

// A batch holds as much as a page of blocks, which is more than an HTML page (#9237).
func TestBatchLargerThanAnHTMLPage(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	c := command{root: t.TempDir(), exe: exe, core: "/nonexistent/tmt", out: &out, json: true}
	run := func(input string, args ...string) object {
		t.Helper()
		out.Reset()
		c.stdin = strings.NewReader(input)
		if err := c.local(t.Context(), args); err != nil {
			t.Fatal(err)
		}
		var v object
		if err := json.Unmarshal(out.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	id := run("", "page", "create", "--title", "Large", "--no-open")["pageId"].(string)
	var ops []string
	for range 50 {
		ops = append(ops, `{"op":"insert","type":"paragraph","text":"`+strings.Repeat("a", 45<<10)+`"}`)
	}
	run("["+strings.Join(ops, ",")+"]", "block", "batch", id, "--file", "-")
	if rows := run("", "block", "ls", id)["blocks"].([]any); len(rows) != len(ops) {
		t.Fatalf("the page has %d of %d blocks", len(rows), len(ops))
	}
}

func TestOfflineBlockTypes(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	read := func(args ...string) string {
		t.Helper()
		var out, stderr bytes.Buffer
		if code := Run(args, nil, &out, &stderr, nil); code != 0 || stderr.Len() != 0 {
			t.Fatalf("%v: %d %s", args, code, stderr.String())
		}
		return out.String()
	}
	text := read("block", "types")
	help := read("block", "--help")
	var catalog struct{ Types []object }
	if err := json.Unmarshal([]byte(read("block", "types", "--json")), &catalog); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, spec := range catalog.Types {
		name := spec["type"].(string)
		names = append(names, name)
		cmd := spec["example"].(object)["command"].(string)
		if !strings.Contains(text, "  example: "+cmd+"\n") || !strings.HasPrefix(cmd, "tmt colab block insert PAGE --type "+name+" ") || !strings.HasSuffix(cmd, " --json") {
			t.Fatal(cmd)
		}
		if name == "heading" {
			level := spec["props"].([]any)[0].(object)
			if level["name"] != "level" || level["min"] != float64(2) || level["max"] != float64(3) || level["default"] != "2" || spec["richText"] != true || spec["retypeable"] != true {
				t.Fatal(spec)
			}
		}
		if name == "question" {
			desc := spec["props"].([]any)[1].(object)
			if desc["name"] != "description" || desc["required"] != true || spec["retypeable"] != false || spec["richText"] != false {
				t.Fatal(spec)
			}
		}
	}
	want := "paragraph, quote, divider, heading, list, todo, table, card, question, callout, code, image, mockup, work-bundle, page-view, chart, diagram"
	if strings.Join(names, ", ") != want || !strings.Contains(help, "Types: "+want+".") {
		t.Fatal(names, help)
	}
	for _, part := range []string{"heading (rich text)", "level (2..3, default 2)", "due (YYYY-MM-DD)", "kind (bar|stacked-bar|meter, required)", `--text $'flowchart LR\n  A[Build] --> B[Ship]'`} {
		if !strings.Contains(text, part) {
			t.Errorf("missing %q", part)
		}
	}
}

func TestCatalogExamplesInsert(t *testing.T) {
	_, run := testLocalCommand(t)
	var out bytes.Buffer
	if err := (&command{json: true, out: &out}).blockTypes(); err != nil {
		t.Fatal(err)
	}
	var catalog struct {
		Types []struct {
			Type    string
			Example struct {
				Props json.RawMessage
				Text  string
			}
		}
	}
	if err := json.Unmarshal(out.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	id := run("page", "create", "--title", "Catalog", "--no-open")["pageId"].(string)
	for _, spec := range catalog.Types {
		args := []string{"block", "insert", id, "--type", spec.Type}
		if spec.Example.Props != nil {
			args = append(args, "--props", string(spec.Example.Props))
		}
		if spec.Example.Text != "" {
			args = append(args, "--text", spec.Example.Text)
		}
		run(args...)
	}
	rows := run("block", "ls", id)["blocks"].([]any)
	if len(rows) != 17 {
		t.Fatal(len(rows))
	}
	for i, row := range rows {
		if got := row.(object)["type"]; got != catalog.Types[i].Type {
			t.Fatalf("example %d stored as %v", i, got)
		}
	}
}

func TestStructuredPageOfflineAndServing(t *testing.T) {
	root, err := os.MkdirTemp("", "cb-")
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
	run := func(input string, args ...string) object {
		t.Helper()
		buf.Reset()
		c.stdin = strings.NewReader(input)
		if err := c.local(t.Context(), args); err != nil {
			t.Fatalf("%s: %v", args, err)
		}
		var result object
		if err := json.Unmarshal(buf.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	id := run("", "page", "create", "--structured", "--title", "Planning", "--no-open")["pageId"].(string)
	inserted := run("", "block", "insert", id, "--type", "paragraph", "--text", "Before")
	block := inserted["blockIds"].([]any)[0].(string)
	offline := run("", "open", id[:8], "--block", block)
	if offline["pageId"] != id || offline["running"] != false || offline["link"] != nil || offline["path"] != "/colab/p/"+id[:8]+"#anchor=block-"+block || offline["next"].([]any)[0] != "tmt colab serve" {
		t.Fatalf("offline link: %v", offline)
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
	c.core = filepath.Join(t.TempDir(), "fixture-core")
	if err := os.WriteFile(c.core, []byte(`#!/bin/sh
case "$*" in
 "remote status --machine --json") echo '{"running":true,"origin":"http://127.0.0.1:8888","path":"/r/abcdefghijklmnop","machineId":"55555555-5555-4555-8555-555555555555"}' ;;
 "remote members --json --limit 10") echo '{"members":[],"nextCursor":null}' ;;
 *) echo unexpected > "$0.unexpected"; exit 1 ;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	home := run("", "open")
	if home["pageId"] != nil || home["link"] != "http://127.0.0.1:8888/colab/" || home["running"] != true || home["paired"] != false {
		t.Fatalf("home: %v", home)
	}
	link := run("", "open", id, "--block", block, "--open")
	if link["opened"] != false || link["shortLink"] != link["link"] || link["link"] != "http://127.0.0.1:8888"+offline["path"].(string) {
		t.Fatalf("block link: %v", link)
	}
	if _, err := os.Stat(c.core + ".unexpected"); !os.IsNotExist(err) {
		t.Fatal("unexpected Remote call for JSON link")
	}
	c.core = "/nonexistent/tmt"
	changed := run(`[{"op":"text","id":"`+block+`","replace":{"find":"Before","with":"After"}},{"op":"insert","type":"heading","text":"Next","props":{"level":2}}]`, "block", "batch", id, "--file", "-")
	if changed["revision"] == inserted["revision"] || len(changed["blockIds"].([]any)) != 1 {
		t.Fatal("missing publication")
	}
	ops, ok := changed["ops"].([]any)
	dropped, hasDrops := changed["droppedHunks"].([]any)
	if !ok || len(ops) != 2 || ops[0].(object)["id"] != block || ops[0].(object)["op"] != "text" || ops[1].(object)["id"] != changed["blockIds"].([]any)[0] || !hasDrops || len(dropped) != 0 {
		t.Fatal("incorrect block receipt", changed)
	}
	got := run("", "block", "get", id, block)
	if got["revision"] != changed["revision"] || got["block"].(object)["base"] != "After" {
		t.Fatal("read did not see the committed batch")
	}
	c.stdin = strings.NewReader(`[{"op":"delete","id":"` + block + `"},{"op":"insert","type":"bogus"}]`)
	if err := c.local(t.Context(), []string{"block", "batch", id, "--file", "-"}); err == nil {
		t.Fatal("accepted malformed batch")
	}
	if run("", "block", "get", id, block)["revision"] != changed["revision"] {
		t.Fatal("partial write")
	}
	title := run("", "page", "title", id, "Weekly", "--expected-revision", changed["revision"].(string))
	if err := c.local(t.Context(), []string{"page", "state", id, "done", "--expected-revision", changed["revision"].(string)}); err == nil {
		t.Fatal("accepted a stale edit")
	}
	run("", "page", "set", id, "--team", "planning", "--priority", "high", "--expected-revision", title["revision"].(string))
	meta := run("", "page", "read", id)["meta"].(object)
	if meta["title"] != "Weekly" || meta["priority"] != "high" || meta["team"] != "planning" {
		t.Fatal("metadata missing")
	}
	if run("", "threads", id)["title"] != "Weekly" {
		t.Fatal("wrong discussion page")
	}
	rows := run("", "block", "ls", id)["blocks"].([]any)
	if len(rows) != 2 || rows[0].(object)["id"] != block {
		t.Fatal("unstable block order")
	}
	run("", "block", "delete", id, block)
	if err := c.local(t.Context(), []string{"open", id, "--block", block}); err == nil || err.Error() != "COLAB_BLOCK_NOT_FOUND" {
		t.Fatalf("deleted block: %v", err)
	}
	if len(run("", "block", "ls", id)["blocks"].([]any)) != 1 || len(run("", "block", "ls", id, "--all")["blocks"].([]any)) != 2 {
		t.Fatal("incorrect deleted block visibility")
	}
	second := run("", "page", "create", "--title", "Second", "--no-open")["pageId"].(string)
	if err := c.local(t.Context(), []string{"page", "set", second, "--team", "planning"}); err == nil || err.Error() != "COLAB_TEAM_TAKEN" {
		t.Fatal("duplicated team", err)
	}
	const firstTopic = "abcd1000-0000-4000-8000-000000000001"
	const secondTopic = "abcd2000-0000-4000-8000-000000000002"
	for _, key := range []string{firstTopic, secondTopic} {
		run("", "block", "insert", id, "--id", key, "--type", "heading", "--props", `{"topic":true}`, "--text", "A topic")
	}
	topics := run("", "block", "ls", id, "--topics")["blocks"].([]any)
	if len(topics) != 2 || topics[0].(object)["topicCode"] != "T-ABCD" || topics[1].(object)["topicCode"] != "T-ABCD2" {
		t.Fatalf("topics: %v", topics)
	}
	ref := run("", "block", "link", id, "T-ABCD2")["reference"].(string)
	if ref != "colab://block/"+id+"/"+secondTopic || run("", "block", "get", id, ref)["block"].(object)["id"] != secondTopic {
		t.Fatal(ref)
	}
	if err := c.local(t.Context(), []string{"block", "link", second, ref}); err == nil {
		t.Fatal("foreign reference accepted")
	}
	run("", "block", "delete", id, "T-ABCD")
	topics = run("", "block", "ls", id, "--topics")["blocks"].([]any)
	if len(topics) != 1 || topics[0].(object)["topicCode"] != "T-ABCD2" || topics[0].(object)["props"].(object)["code"] != "T-ABCD2" {
		t.Fatal("topic identity changed", topics)
	}
	run("", "page", "set", id, "--clear-team")
	run("", "page", "set", second, "--team", "planning")
}
func TestAnchorsUseOriginalSource(t *testing.T) {
	got, err := replaceAnchors("a b", []string{"b", "a"}, []string{"c", "b"})
	if err != nil || got != "b c" {
		t.Fatal(got, err)
	}
	for _, finds := range [][]string{{"aa"}, {"ab", "bc"}, {"missing"}} {
		if _, err := replaceAnchors("aaabc", finds, make([]string, len(finds))); err == nil {
			t.Fatal(finds)
		}
	}
}

// namedPages answers a selector as the owner's store does.
type namedPages map[string][]colabstore.NamedPage

func (n namedPages) NamedPages(_ context.Context, selector string) (*colabstore.NamedPages, error) {
	return &colabstore.NamedPages{Pages: n[selector]}, nil
}

func TestAPageSelectorOpensOneLivePageOrSaysWhyNot(t *testing.T) {
	const live = "aaaaaaaa-1111-4111-8111-111111111111"
	const gone = "aaaaaaaa-2222-4222-8222-222222222222"
	pages := namedPages{
		"W-1":      {{ID: live}},
		"W-2":      {{ID: gone, Deleted: true}},
		"aaaaaaaa": {{ID: live}, {ID: gone, Deleted: true}},
	}
	for _, c := range []struct{ selector, id, refusal string }{
		{"W-1", live, ""},
		{"W-2", gone, "COLAB_PAGE_DELETED"},
		{"aaaaaaaa", "", "COLAB_PAGE_AMBIGUOUS"},
		{"W-9", "", "COLAB_PAGE_NOT_FOUND"},
	} {
		id, err := onePage(t.Context(), pages, c.selector)
		refusal := ""
		if err != nil {
			refusal = err.Error()
		}
		if id != c.id || refusal != c.refusal {
			t.Errorf("%s: %q %q, want %q %q", c.selector, id, refusal, c.id, c.refusal)
		}
	}
}

func TestWorkNumberOperandsAndOutput(t *testing.T) {
	c, run := testLocalCommand(t)
	created := run("page", "create", "--title", "Plan", "--no-open")
	id := created["pageId"].(string)
	if created["workNumber"] != "W-1" {
		t.Fatal(created)
	}
	if shown := run("page", "show", "w-1")["page"].(object); shown["pageId"] != id || shown["workNumber"] != "W-1" {
		t.Fatal(shown)
	}
	if opened := run("open", "W-1", "--no-open"); opened["pageId"] != id || opened["workNumber"] != "W-1" {
		t.Fatal(opened)
	}
	// expandPageID takes the number wherever a page ID is accepted.
	run("block", "insert", "W-1", "--type", "paragraph", "--text", "Numbered")
	if read := run("page", "read", "W-1"); read["pageId"] != id || !strings.Contains(fmt.Sprint(read["blocks"]), "Numbered") {
		t.Fatal(read)
	}
	if err := c.local(t.Context(), []string{"page", "show", "W-2"}); err == nil || err.Error() != "COLAB_PAGE_NOT_FOUND" {
		t.Fatal(err)
	}
	// A deleted sub-page keeps its number, which opens nothing.
	child := run("subpage", "create", "W-1", "--title", "Part")["childPage"].(string)
	operation, revision := newID(), run("ls")["revision"].(string)
	for range 2 { // A delete retried under its operation names the page it deleted.
		if err := c.pagePolicy(t.Context(), "delete", []string{child[:8], "--yes", "--operation-id", operation, "--expected-revision", revision}); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.local(t.Context(), []string{"page", "show", "W-2"}); err == nil || err.Error() != "COLAB_PAGE_DELETED" {
		t.Fatal(err)
	}
	if part := run("subpage", "ls", "W-1")["subpages"].([]any)[0].(object); part["pageId"] != child || part["workNumber"] != "W-2" {
		t.Fatal(part)
	}
	var human bytes.Buffer
	c.out, c.json = &human, false
	if err := c.local(t.Context(), []string{"page", "show", "W-1"}); err != nil || !strings.HasPrefix(human.String(), "W-1 "+id+" Plan") {
		t.Fatalf("%q %v", human.String(), err)
	}
}

func TestATerminalShowsATitleOnOneLine(t *testing.T) {
	c, run := testLocalCommand(t)
	const title = "Plan\u202e \x1b[2J\nB"
	id := run("page", "create", "--title", title, "--no-open")["pageId"].(string)
	child := run("subpage", "create", id, "--title", "Part")["childPage"].(string)
	run("page", "title", child, title, "--expected-revision", run("page", "read", child)["revision"].(string))
	if got := run("page", "show", id)["page"].(object)["title"]; got != title {
		t.Fatalf("the stored title is another one: %q", got)
	}
	c.json = false
	for want, args := range map[string][]string{
		" Plan [2J B todo\n":                 {"page", "show", id},
		"Plan [2J B  in-progress (0/1 done)": {"subpage", "ls", id},
	} {
		var human bytes.Buffer
		c.out = &human
		err := c.local(t.Context(), args)
		if text := human.String(); err != nil || !strings.Contains(text, want) || strings.ContainsAny(text, "\u202e\x1b") || strings.Count(text, "[2J B") != strings.Count(text, "\n") {
			t.Errorf("%v: %q %v", args, text, err)
		}
	}
}

func testLocalCommand(t *testing.T) (*command, func(...string) object) {
	t.Helper()
	root, err := os.MkdirTemp("", "cd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { colabpages.RemoveAll(root) })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	c := command{root: root, exe: exe, core: "/nonexistent/tmt", out: &buf, json: true}
	// exe is this test binary: a background start would run the tests again.
	c.start = func(serveOptions) (object, error) {
		return nil, extserve.NewStartupError("COLAB_START_FAILED", "A test starts no background serve.")
	}
	run := func(args ...string) object {
		t.Helper()
		buf.Reset()
		if err := c.local(t.Context(), args); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		var got object
		if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	return &c, run
}

func TestQuestionBlockReadAndList(t *testing.T) {
	_, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Release date", "--no-open")["pageId"].(string)
	inserted := run("block", "insert", id, "--type", "question", "--text", "Which day?", "--props", `{"kind":"short","description":"For the review meeting."}`)
	block := inserted["blockIds"].([]any)[0]
	for _, rows := range []any{run("page", "read", id)["questionStates"], run("question", "ls", id)["questions"]} {
		questions := rows.([]any)
		if len(questions) != 1 || questions[0].(object)["title"] != "Which day?" || questions[0].(object)["id"] != block {
			t.Fatal(questions)
		}
	}
}

func TestQuestionTransitions(t *testing.T) {
	c, run := testLocalCommand(t)
	c.stdin = strings.NewReader("")
	id := run("page", "create", "--html", "--layout", "column", "--reason", "Review", "--title", "Review", "--file", "-", "--no-open")["pageId"].(string)
	q, agent := newID(), newID()
	added := run("question", "add", id[:8], "--id", q, "--title", "Ready?", "--agent", agent)
	if added["identityVerified"] != false {
		t.Fatal(added)
	}
	check := func(state, title string) {
		t.Helper()
		read := run("page", "read", id)
		list := read["meta"].(object)["questions"].([]any)
		if len(list) != 1 {
			t.Fatal(list)
		}
		entry := list[0].(object)
		if entry["id"] != q || entry["title"] != title || entry["state"] != state || entry["agent"].(object)["id"] != agent {
			t.Fatal(entry)
		}
		got := run("question", "ls", id[:8])
		rows := got["questions"].([]any)
		if got["pageId"] != id || got["revision"] != read["revision"] || len(rows) != 1 || rows[0].(object)["state"] != state || rows[0].(object)["title"] != title {
			t.Fatal(got)
		}
	}
	check("open", "Ready?")
	run("question", "handle", id, q, "--expected-revision", added["revision"].(string))
	if err := c.local(t.Context(), []string{"question", "reopen", id, q, "--expected-revision", added["revision"].(string)}); err != colabstore.ErrConflict {
		t.Fatalf("stale reopen: %v", err)
	}
	check("handled", "Ready?")
	run("question", "add", id, "--id", q, "--title", "Release?")
	check("handled", "Release?")
	run("question", "reopen", id, q)
	check("open", "Release?")
}

func TestDashboardCreateOfflineAndServing(t *testing.T) {
	c, run := testLocalCommand(t)
	create := func(title string) string {
		t.Helper()
		result := run("dashboard", "create", "--title", title, "--json")
		id := result["pageId"].(string)
		if result["opened"] != false || result["path"] != "/colab/p/"+id[:8] {
			t.Fatal(result)
		}
		return id
	}
	first := create("Team")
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
	second := create("Release")
	if err := c.local(t.Context(), []string{"dashboard", "create", "--title", "X", "--structured"}); err == nil {
		t.Fatal("accepted a blocks flag")
	}
	for id, title := range map[string]string{first: "Team", second: "Release"} {
		got := run("page", "read", id, "--json")
		meta := got["meta"].(object)
		dash := run("dashboard", "read", id[:8])
		if dash["revision"] != got["revision"] || dash["pageType"] != "shell" || dash["title"] != title {
			t.Fatal(dash)
		}
		shell := dash["shell"].(object)
		if meta["pageType"] != "shell" || meta["title"] != title || shell["version"] != float64(1) || len(shell["items"].(object)) != 0 || len(shell["order"].([]any)) != 0 || got["blocks"] != nil || got["source"] != "" {
			t.Fatal(got)
		}
	}
	run("page", "create", "--title", "Normal", "--no-open")
	catalog, err := s.Catalog(t.Context())
	if err != nil || len(catalog.Pages) != 3 {
		t.Fatalf("catalog %#v: %v", catalog, err)
	}
	for _, p := range catalog.Pages {
		want := "W-1"
		if p.ID == first || p.ID == second {
			want = ""
		}
		if p.WorkNumber != want {
			t.Fatalf("%s got work number %q want %q", p.ID, p.WorkNumber, want)
		}
	}
}

func TestPageCreationRecordsObservedCallerAndMachine(t *testing.T) {
	root, err := os.MkdirTemp("", "cp-")
	if err != nil {
		t.Fatal(err)
	}
	defer colabpages.RemoveAll(root)
	core := filepath.Join(root, "core")
	const agent = "10000000-0000-4000-8000-000000000001"
	const machine = "40000000-0000-4000-8000-000000000001"
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	c := command{root: root, exe: exe, core: core, out: &buf, json: true}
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
	for _, id := range []string{agent, "invalid"} {
		script := `#!/bin/sh
case "$*" in
"identity show --json") echo '{"identity":{"name":"Reviewer","id":"` + id + `"}}' ;;
"remote status --machine --json") echo '{"running":true,"origin":"http://127.0.0.1:53253","path":"/r/abcdefghijkl2345","machineId":"` + machine + `"}' ;;
*) exit 1 ;;
esac
`
		if err := os.WriteFile(core, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		c.stdin = strings.NewReader("<p>Read this</p>")
		got := run("page", "create", "--title", "Review", "--html", "--file", "-", "--layout", "column", "--reason", "Review notes", "--no-open")
		read := run("page", "read", got["pageId"].(string))
		meta := read["meta"].(object)
		if read["originalAuthor"] != "Reviewer" || read["publisherAgent"] != "Reviewer" {
			t.Fatal(read)
		}
		if meta["publisherAgent"] != "Reviewer" || meta["originalAuthor"] != "Reviewer" {
			t.Fatal(meta)
		}
		if id != agent {
			if read["owner"] != nil || meta["creator"] != nil || meta["creationRecipient"] != nil {
				t.Fatal(meta)
			}
			continue
		}
		owner := object{"id": agent, "name": "Reviewer"}
		if fmt.Sprint(read["owner"]) != fmt.Sprint(owner) || fmt.Sprint(meta["owner"]) != fmt.Sprint(owner) || meta["creator"] != nil || meta["creationRecipient"] != nil {
			t.Fatal(meta)
		}
		publisher := strings.ReplaceAll(strings.ReplaceAll(script, "Reviewer", "Publisher"), agent, newID())
		if err := os.WriteFile(core, []byte(publisher), 0700); err != nil {
			t.Fatal(err)
		}
		pageID := got["pageId"].(string)
		run("page", "patch", pageID, "--find", "Read this", "--replace", "Revised")
		revised := run("page", "read", pageID)
		if revised["publisherAgent"] != "Publisher" || revised["originalAuthor"] != "Reviewer" || fmt.Sprint(revised["owner"]) != fmt.Sprint(owner) {
			t.Fatal("patch did not preserve attribution", revised["publisherAgent"], revised["originalAuthor"])
		}
	}
}

func TestSubpageListAndShowReadCommittedChildren(t *testing.T) {
	c, run := testLocalCommand(t)
	create := func(title string) string {
		return run("page", "create", "--title", title, "--no-open")["pageId"].(string)
	}
	parent, child, second := create("Parent"), create("Structured child"), create("Second")
	if err := c.local(t.Context(), []string{"dashboard", "read", parent}); err == nil {
		t.Fatal("accepted a block page as a dashboard")
	}
	for _, key := range []string{child, second} {
		if err := c.structured(t.Context(), parent, "", "work", "subpage.attach", object{"pageId": key}, object{}); err != nil {
			t.Fatal(err)
		}
	}
	run("page", "state", child, "done")
	run("page", "state", second, "in-progress")
	serveLocalCommand(t, c)
	got := run("subpage", "ls", parent[:8])
	ids := got["children"].([]any)
	progress := got["progress"].(object)
	if len(ids) != 2 || ids[0] != child || ids[1] != second || got["stage"] != "in-progress" || progress["done"] != float64(1) || progress["inProgress"] != float64(1) {
		t.Fatal(got)
	}
	shown := run("show", child)
	row := shown["page"].(object)
	if row["title"] != "Structured child" || row["state"] != "done" || row["progress"].(object)["total"] != float64(0) || shown["membershipHead"].(object)["revision"] != got["membershipHead"].(object)["revision"] {
		t.Fatal(shown)
	}
	if blocks := run("block", "ls", child)["blocks"].([]any); len(blocks) != 0 {
		t.Fatal(blocks)
	}
	run("archive", second)
	got = run("subpage", "ls", parent)
	if len(got["children"].([]any)) != 2 || got["subpages"].([]any)[1].(object)["archived"] != true || got["stage"] != "done" || got["progress"].(object)["total"] != float64(1) {
		t.Fatal(got)
	}
}

func TestBlockPropsTakeRepeatedPairs(t *testing.T) {
	var c command
	block := "10000000-0000-4000-8000-000000000001"
	ops, err := c.blockOps("props", []string{block, "--set", "checked=true", "--set", "label=Ship it", "--set", "progress=", "--unset", "color"})
	if err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(ops)
	if want := `[{"id":"` + block + `","op":"props","set":{"checked":true,"label":"Ship it"},"unset":["progress","color"]}]`; string(got) != want {
		t.Fatalf("%s", got)
	}
	if _, err = c.blockOps("props", []string{block, "--set", "checked"}); err == nil {
		t.Fatal("accepted --set without a value")
	}
	if ops, err = c.blockOps("props", []string{block, "--set", `{"checked":false}`}); err != nil || ops[0].(object)["set"].(object)["checked"] != false {
		t.Fatal("JSON --set no longer accepted", err)
	}
}

func TestBlockWritesReadMarkdownMarkersAndBareURLs(t *testing.T) {
	_, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Marks", "--no-open")["pageId"].(string)
	insert := func(args ...string) object {
		t.Helper()
		out := run(append([]string{"block", "insert", id}, args...)...)
		block := out["blockIds"].([]any)[0].(string)
		return run("block", "get", id, block)["block"].(object)
	}
	marked := insert("--type", "paragraph", "--text", "Ship **Friday** see https://x.example/a.")
	text := marked["text"].(object)
	names := []string{}
	for _, m := range text["marks"].([]any) {
		names = append(names, m.(object)["mark"].(string))
	}
	if text["s"] != "Ship Friday see https://x.example/a." || !slices.Contains(names, "bold") || !slices.Contains(names, "link") {
		t.Fatal("marked text", text)
	}
	literal := insert("--type", "paragraph", "--text", "Literal **stars** stay.", "--no-markdown")
	if s := literal["text"].(object)["s"]; s != "Literal **stars** stay." {
		t.Fatal("literal", s)
	}
	if divider := insert("--type", "paragraph", "--text=---"); divider["type"] != "divider" || divider["text"] != nil {
		t.Fatal("divider", divider)
	}
	quote := insert("--type", "paragraph", "--text", "> Said *once*")
	if quote["type"] != "quote" || quote["text"].(object)["s"] != "Said once" {
		t.Fatal("quote", quote)
	}
}

func TestBlockTextMarksTakeCheckedValues(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Marks", "--no-open")["pageId"].(string)
	block := run("block", "insert", id, "--type", "paragraph", "--text", "Ship it now", "--no-markdown")["blockIds"].([]any)[0].(string)
	run("block", "text", id, block, "--mark", "bold", "--from", "0", "--to", "4")
	run("block", "text", id, block, "--mark", "color", "--value", "red", "--from", "5", "--to", "7")
	marks := run("block", "get", id, block)["block"].(object)["text"].(object)["marks"].([]any)
	if len(marks) != 2 {
		t.Fatal(marks)
	}
	for _, bad := range [][]string{{"--mark", "color", "--value", "#ff0000", "--from", "0", "--to", "4"}, {"--mark", "color", "--from", "0", "--to", "4"}, {"--mark", "shout", "--from", "0", "--to", "4"}} {
		err := c.local(t.Context(), append([]string{"block", "text", id, block}, bad...))
		if !errors.Is(err, errInputInvalid) {
			t.Fatal(bad, err)
		}
	}
	run("block", "text", id, block, "--mark", "bold", "--from", "0", "--to", "4", "--clear")
	if marks := run("block", "get", id, block)["block"].(object)["text"].(object)["marks"].([]any); len(marks) != 1 {
		t.Fatal("clear", marks)
	}
	if err := c.local(t.Context(), []string{"block", "detach", id, "not-an-id"}); !errors.Is(err, errInputInvalid) {
		t.Fatal("detach", err)
	}
	if err := c.local(t.Context(), []string{"block", "detach", id, newID()}); err == nil {
		t.Fatal("detached an attachment the page does not list")
	}
}

func TestBlockTableCommands(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Plan", "--no-open")["pageId"].(string)
	table := run("block", "insert", id, "--type", "table", "--props", `{"columns":[{"id":"a","name":"Item"}]}`)["blockIds"].([]any)[0].(string)
	edit := func(args ...string) object { return run(append([]string{"block", "table", id, table}, args...)...) }
	columns := func() []any {
		return run("block", "get", id, table)["block"].(object)["props"].(object)["columns"].([]any)
	}
	edit("add-column", "--column", "b", "--name", "State", "--width", "narrow", "--hide-narrow", "--first")
	if col := columns()[0].(object); col["id"] != "b" || col["hideNarrow"] != true || col["width"] != "narrow" {
		t.Fatal(col)
	}
	edit("rename-column", "--column", "b", "--name", "Status")
	edit("move-column", "--column", "b", "--after", "a")
	if col := columns()[1].(object); col["name"] != "Status" {
		t.Fatal(col)
	}
	added := edit("add-row", "--cell", "a=**Ship**", "--cell", "b=x=y")
	row := added["blockIds"].([]any)[0].(string)
	if op := added["ops"].([]any)[0].(object); op["id"] != row || op["op"] != "table.add-row" {
		t.Fatal(added)
	}
	path := filepath.Join(t.TempDir(), "base")
	if got := run("block", "get", id, row, "--cell=a", "--write-text", path)["block"].(object)["base"]; got != "Ship" {
		t.Fatal(got)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "Ship" {
		t.Fatal(string(b), err)
	}
	edit("set-cell", "--row", row, "--column", "a", "--text", "**Ready**", "--base-file", path, "--no-markdown")
	for col, want := range map[string]string{"a": "**Ready**", "b": "x=y"} {
		if got := run("block", "get", id, row, "--cell", col)["block"].(object)["base"]; got != want {
			t.Fatal(got)
		}
	}
	before := run("block", "list", id)["revision"]
	if err := c.local(t.Context(), []string{"block", "table", id, table, "set-cell", "--column", "a", "--row", row}); !errors.Is(err, errInputInvalid) {
		t.Fatal(err)
	}
	if run("block", "ls", id)["revision"] != before {
		t.Fatal("invalid cell write changed page")
	}
	edit("remove-row", "--row", row)
	edit("remove-column", "--column", "b")
	if len(columns()) != 1 || len(run("block", "ls", id)["blocks"].([]any)) != 1 {
		t.Fatal("row or column still visible")
	}
}

func TestBlockPlacementAndTextFiles(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Outline", "--no-open")["pageId"].(string)
	first := run("block", "insert", id, "--type", "paragraph", "--text", "Start")["blockIds"].([]any)[0].(string)
	c.stdin = strings.NewReader("Next\nline")
	next := run("block", "insert", id, "--type", "paragraph", "--text-file", "-", "--first")["blockIds"].([]any)[0].(string)
	check := func(want string) {
		t.Helper()
		if got := run("block", "ls", id)["blocks"].([]any)[0].(object)["id"]; got != want {
			t.Fatal(got)
		}
	}
	check(next)
	run("block", "move", id, first, "--first")
	check(first)
	run("block", "retype", id, next, "--level=3", "--type", "heading")
	path := filepath.Join(t.TempDir(), "text")
	b := run("block", "get", id, next, "--write-text="+path)["block"].(object)
	if b["type"] != "heading" || b["props"].(object)["level"] != float64(3) || b["base"] != "Next\nline" {
		t.Fatal(b)
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != b["base"] {
		t.Fatal(string(raw), err)
	}
	for _, args := range [][]string{
		{"insert", "--type", "row"}, {"insert", "--type", "bad"}, {"insert", "--type", "paragraph", "--text", "x", "--text-file", path},
		{"move", first, "--after", next, "--first"}, {"move", first, "--first", "--after", next},
		{"retype", first, "--type", "heading", "--level", "1"}, {"retype", first, "--type", "todo", "--level", "2"},
		{"table", first, "unknown"}, {"table", first, "add-column", "--width", "wide", "--column", "x", "--name", "X"},
		{"table", first, "add-row", "--cell", "missing"}, {"untopic", first, "--through", next}, {"move", first, "--through", next}, {"topic"},
	} {
		if _, err := c.blockOps(args[0], args[1:]); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}

func TestATopicIsMadeAndUndone(t *testing.T) {
	_, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Plan", "--no-open")["pageId"].(string)
	add := func(kind, text string) string {
		t.Helper()
		return run("block", "insert", id, "--type", kind, "--text", text)["blockIds"].([]any)[0].(string)
	}
	launch, why, when, next := add("heading", "Launch"), add("paragraph", "Why"), add("paragraph", "When"), add("heading", "Next")
	parents := func() string {
		t.Helper()
		var out []string
		for _, block := range []string{launch, why, when, next} {
			b := run("block", "get", id, block)["block"].(object)
			parent := b["parent"].(string)
			if parent == launch {
				parent = "topic"
			}
			out = append(out, b["type"].(string)+" in "+parent)
		}
		return strings.Join(out, ", ")
	}
	const page = "heading in root, paragraph in root, paragraph in root, heading in root"
	run("block", "topic", id, launch)
	if got := parents(); got != "topic in root, paragraph in topic, paragraph in topic, heading in root" {
		t.Fatal(got)
	}
	var code string
	if topics := run("block", "ls", id, "--topics")["blocks"].([]any); len(topics) != 1 || topics[0].(object)["id"] != launch {
		t.Fatal(topics)
	} else {
		code = topics[0].(object)["topicCode"].(string)
	}
	run("block", "props", id, launch, "--set", `owner={"id":"10000000-0000-4000-8000-000000000001","name":"writer"}`)
	run("block", "untopic", id, code)
	if got := parents(); got != page {
		t.Fatal(got)
	}
	run("block", "topic", id, launch, "--through", "colab://block/"+id+"/"+why)
	if got := parents(); got != "topic in root, paragraph in topic, paragraph in root, heading in root" {
		t.Fatal(got)
	}
}

func TestQuestionReaskRecordsRound(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Plan", "--no-open")["pageId"].(string)
	q := run("block", "insert", id, "--type", "question", "--text", "Where?", "--props", `{"kind":"short","description":"Pick a place."}`)["blockIds"].([]any)[0].(string)
	file := filepath.Join(t.TempDir(), "round.json")
	write := func(raw string) {
		t.Helper()
		if err := os.WriteFile(file, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run("question", "handle", id, q)
	args := []string{"question", "reask", id, q, "--file", file}
	write(`{"title":"When?","description":"Pick a time."}`)
	receipt := run(args...)
	if op := receipt["ops"].([]any)[0].(object); op["op"] != "reask" || op["id"] != q {
		t.Fatal(op)
	}
	if question := run("question", "ls", id)["questions"].([]any)[0].(object); question["id"] != q || question["state"] != "open" || question["title"] != "When?" {
		t.Fatal(question)
	}
	b := run("block", "get", id, q)["block"].(object)
	props := b["props"].(object)
	old := props["rounds"].([]any)[0].(object)
	if b["base"] != "When?" || props["description"] != "Pick a time." || props["round"] != float64(2) || old["title"] != "Where?" || old["description"] != "Pick a place." {
		t.Fatal(b)
	}
	for _, raw := range []string{`{}`, `{"title":"Lost","state":"answered"}`, `{"round":4}`, `{"kind":"invalid"}`} {
		write(raw)
		if err := c.local(t.Context(), args); err == nil {
			t.Fatal("accepted", raw)
		}
	}
	if run("block", "get", id, q)["revision"] != receipt["revision"] {
		t.Fatal("refused round changed page")
	}
}

// Every page operand resolves through the one owner-catalog resolver (#8039): a unique prefix works
// wherever a full ID does, and an unknown one is named.
func TestPageOperandsTakeUniquePrefixes(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Prefixes", "--no-open")["pageId"].(string)
	prefix := id[:8]
	inserted := run("block", "insert", prefix, "--type", "todo", "--text", "Ship", "--props", `{"assignee":"tmt-tui-lead"}`)
	block := inserted["blockIds"].([]any)[0].(string)
	listed := run("block", "ls", prefix)
	if listed["pageId"] != id || len(listed["blocks"].([]any)) != 1 {
		t.Fatal(listed)
	}
	got := run("block", "get", prefix, block)["block"].(object)
	if got["props"].(object)["assignee"] != "tmt-tui-lead" {
		t.Fatal(got)
	}
	c.stdin = strings.NewReader("<p>Checked.</p>")
	run("check", "-", "--page", prefix)
	unknown := "ffffffff"
	if id[:8] == unknown {
		unknown = "eeeeeeee"
	}
	for _, args := range [][]string{
		{"block", "ls", unknown},
		{"patch", unknown, "--find", "a", "--replace", "b"},
		{"check", "-", "--page", unknown},
	} {
		c.stdin = strings.NewReader("<p>Checked.</p>")
		if err := c.local(t.Context(), args); err == nil || err.Error() != "COLAB_PAGE_NOT_FOUND" {
			t.Fatalf("%v: %v", args, err)
		}
	}
}

// A command the CLI does not have says what it takes instead of a store error (#8039).
func TestUnknownColabOptionsNameTheReason(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Refusals", "--no-open")["pageId"].(string)
	for args, want := range map[string]string{
		"block": "Name a block command and a page",
		"question add PAGE --id " + newID() + " --choice A": "does not take --choice",
		"threads reply PAGE --thread " + newID():            "replies are written in the browser",
	} {
		argv := strings.Fields(strings.ReplaceAll(args, "PAGE", id))
		err := c.local(t.Context(), argv)
		if !errors.Is(err, errInputInvalid) || !strings.Contains(err.Error(), want) {
			t.Fatalf("%v: %v", argv, err)
		}
	}
}

// #8081: grep and find/replace read HTML source; on a page of blocks they name
// the block commands instead of a bare store error, and change nothing.
func TestSourceOperationsOnBlocksPageNameBlockCommands(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Tracker", "--no-open")["pageId"].(string)
	run("block", "insert", id, "--type", "paragraph", "--text", "W-116 tracked")
	before := run("page", "read", id)["revision"]
	for _, args := range [][]string{
		{"page", "read", id, "--grep", "W-116", "--context", "4"},
		{"page", "read", id, "--lines", "1:1"},
		{"patch", id, "--find", "W-116 tracked", "--replace", "W-117 tracked"},
	} {
		err := c.local(t.Context(), args)
		if !errors.Is(err, errInputInvalid) || !strings.Contains(err.Error(), "page of blocks") || !strings.Contains(err.Error(), "tmt colab block text PAGE BLOCK --find") {
			t.Fatalf("%v: %v", args, err)
		}
	}
	if after := run("page", "read", id); after["revision"] != before || !strings.Contains(fmt.Sprint(after["blocks"]), "W-116 tracked") {
		t.Fatal(after)
	}
}

// #8988: a plain read of a page without HTML source printed nothing and
// succeeded, so the page looked empty.
func TestAPlainReadOfAPageWithoutSourceNamesTheCommand(t *testing.T) {
	c, run := testLocalCommand(t)
	blocks := run("page", "create", "--title", "Tracker", "--no-open")["pageId"].(string)
	run("block", "insert", blocks, "--type", "paragraph", "--text", "hello")
	dashboard := run("dashboard", "create", "--title", "Reading list")["pageId"].(string)
	c.stdin = strings.NewReader("<p>Source</p>")
	html := run("page", "create", "--html", "--layout", "column", "--reason", "Review", "--title", "Source", "--file", "-", "--no-open")["pageId"].(string)
	var out strings.Builder
	c.out, c.json = &out, false
	for id, next := range map[string]string{
		blocks:    "`tmt colab page read " + blocks + " --json`",
		dashboard: "`tmt colab dashboard read " + dashboard + " --json`",
	} {
		if err := c.local(t.Context(), []string{"page", "read", id}); !errors.Is(err, errInputInvalid) || !strings.Contains(err.Error(), next) || out.Len() != 0 {
			t.Fatalf("%v, printed %q", err, out.String())
		}
	}
	if err := c.local(t.Context(), []string{"page", "read", html}); err != nil || out.String() != "<p>Source</p>" {
		t.Fatalf("%v, printed %q", err, out.String())
	}
}

func TestDeletedCardHidesItsChildrenAndABadBatchIsNamed(t *testing.T) {
	var out bytes.Buffer
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	c := command{root: t.TempDir(), exe: exe, core: "/nonexistent/tmt", out: &out, json: true}
	run := func(input string, args ...string) object {
		t.Helper()
		out.Reset()
		c.stdin = strings.NewReader(input)
		if err := c.local(t.Context(), args); err != nil {
			t.Fatalf("%s: %v", args, err)
		}
		var result object
		if err := json.Unmarshal(out.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	id := run("", "page", "create", "--structured", "--title", "Board", "--no-open")["pageId"].(string)
	const card, todo = "00000000-0000-4000-8000-000000000001", "00000000-0000-4000-8000-000000000002"
	run(`[{"op":"insert","id":"`+card+`","type":"card"},{"op":"insert","id":"`+todo+`","type":"todo","parent":"`+card+`","text":"Ship"}]`, "block", "batch", id, "--file", "-")
	run("", "block", "delete", id, card)
	if rows := run("", "block", "ls", id)["blocks"].([]any); len(rows) != 0 {
		t.Fatal("the deleted card's child is listed", rows)
	}
	rows := run("", "block", "ls", id, "--all")["blocks"].([]any)
	if len(rows) != 2 || rows[0].(object)["deleted"] == nil || rows[1].(object)["hidden"] != true {
		t.Fatal("the child reads as live", rows)
	}
	if run("", "block", "get", id, todo)["block"].(object)["hidden"] != true {
		t.Fatal("the child reads as live on its own")
	}
	run("", "block", "delete", id, todo)
	run("", "block", "restore", id, card)
	if rows := run("", "block", "ls", id)["blocks"].([]any); len(rows) != 1 {
		t.Fatal("a child deleted after its card came back with it", rows)
	}

	c.stdin = strings.NewReader(`[{"op":"delete","id":"` + card + `"},{"op":"insert","type":"paragraph","text":"x","before":"` + card + `"}]`)
	err = c.local(t.Context(), []string{"block", "batch", id, "--file", "-"})
	var refused *colabschema.BlockRefused
	if !errors.As(err, &refused) || refused.Code != "COLAB_INPUT_INVALID" || !strings.Contains(err.Error(), "Operation 2 (insert ") || !strings.Contains(err.Error(), `"before"`) {
		t.Fatal(err)
	}
}
