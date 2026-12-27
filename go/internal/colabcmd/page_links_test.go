package colabcmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

func TestPageLinksHelp(t *testing.T) {
	text, ok := helpText([]string{"links"})
	if !ok || !strings.Contains(text, "tmt page links [--dry-run] [--json]") || !strings.Contains(text, "back up the space") {
		t.Fatalf("links help: %s", text)
	}
}

func TestPageLinksScope(t *testing.T) {
	s := pageTargets(&colabstore.Catalog{Pages: []colabstore.CatalogPage{{ID: "12345678-0000-4000-8000-000000000001", WorkNumber: "W-1", ShortLength: 9}}}, "https://home.test")
	for _, v := range []string{
		"https://other.test/p/W-1",
		"https://other.test/search?next=(/p/W-1)",
		"https://other.test/a(/p/W-1)/b",
		"See https://other.test/a((/p/W-1))",
		"https://other.test/a(https://home.test/p/W-1)",
		"//other.test/path(/colab/short/W-1)",
		"https://home.test.evil/p/W-1",
		"https://home.test/user/p/W-1",
		"/p/W-1/other",
		"(/p/W-1)/suffix",
		"/p/W-1)more",
		"(/p/W-1",
		"(/p/W-1),(/p/W-1)",
		"/p/W-1.txt",
		"/p/W-2",
		"/p/12345678",
		"text/p/W-1",
		"//other/p/W-1",
		"https://elsewhere.test/?next=/p/W-1",
		"/page/W-1",
		"/p/W-1#space=foreign",
		"/p/W-1?space=foreign",
		"/p/W-1#%70ath=/pages/elsewhere",
	} {
		if runs, _ := s.spans(v, false, nil); len(runs) != 0 {
			t.Errorf("unexpected edit to %s: %v", v, runs)
		}
	}
	for _, href := range []string{"(/p/W-1)", "/p/W-1.", "https://other.test/?next=(/p/W-1)"} {
		if spans, left := s.spans(href, true, nil); len(spans) != 0 || left != 1 {
			t.Fatalf("structured link changed: %q %v %d", href, spans, left)
		}
	}
	const old = "See (/p/W-1) and /colab/short/12345678-0 and (/colab/p/W-1), https://home.test/p/W-1?read=1#heading and /colab/pages/12345678-0000-4000-8000-000000000001."
	const want = "See (/page/W-1) and /page/12345678-0 and (/page/W-1), https://home.test/page/W-1?read=1#heading and /page/12345678-0000-4000-8000-000000000001."
	spans, left := s.spans(old, false, nil)
	got := old
	for _, r := range slices.Backward(spans) {
		got = got[:r.start] + r.replacement + got[r.end:]
	}
	if left != 0 || len(spans) != 5 || got != want {
		t.Fatal(got)
	}
}

func TestPageLinksOnCopy(t *testing.T) {
	c, run := testLocalCommand(t)
	source := c.root
	dest := run("create", "--title", "Target", "--no-open")["pageId"].(string)
	id := run("create", "--title", "Source", "--no-open")["pageId"].(string)
	const foreign = "https://other.test/search?next=(/p/W-1) https://other.test/a(/p/W-1)/b"
	old := "See /colab/p/" + dest + "#block-x and /p/" + dest[:8] + ". " + foreign + " See (/p/W-1)"
	want := "See /page/" + dest + "#block-x and /page/" + dest[:8] + ". " + foreign + " See (/page/W-1)"
	block := run("block", "insert", id, "--type", "paragraph", "--text", old, "--no-markdown")["blockIds"].([]any)[0].(string)
	// Pasted URLs normally get link marks. Reproduce unmarked prose from older pages.
	run("block", "text", id, block, "--mark", "link", "--from", "0", "--to", strconv.Itoa(len(old)), "--clear")
	run("block", "text", id, block, "--mark", "bold", "--from", "0", "--to", "3")
	archived := run("create", "--title", "Archived", "--no-open")["pageId"].(string)
	run("block", "insert", archived, "--type", "paragraph", "--text", old)
	run("archive", archived)
	html := `<a href="/colab/p/` + dest + `">Original link</a>`
	c.stdin = strings.NewReader(html)
	legacy := run("create", "--html", "--layout", "column", "--reason", "Existing source", "--title", "Legacy", "--file", "-", "--no-open")["pageId"].(string)
	dashboard := run("dashboard", "create", "--title", "Dashboard")["pageId"].(string)
	copyRoot := filepath.Join(t.TempDir(), "copy")
	snapshot, err := serve.Backup(t.Context(), source, c.exe, c.core, copyRoot)
	if err != nil {
		t.Fatal(err)
	}
	restoreLinkKey(t, snapshot, copyRoot)
	c.root = copyRoot
	read := func() string { return run("block", "get", id, block)["block"].(object)["base"].(string) }
	preview := run("links", "--dry-run")
	if preview["links"] != 3.0 || preview["pages"] != 1.0 || preview["backup"] != nil || preview["skipped"].(object)[archived] != "archived" || read() != old {
		t.Fatal(preview)
	}
	if err := c.rewriteLinks(t.Context(), "", copyRoot, false); err == nil || read() != old {
		t.Fatal("a failed backup must stop before editing", err)
	}
	applied := run("links")
	if applied["links"] != 3.0 || applied["pages"] != 1.0 || read() != want {
		t.Fatal(applied, read())
	}
	for _, report := range []object{preview, applied} {
		if report["unresolvedByPage"].(object)[id] != 2.0 {
			t.Fatal("foreign addresses must be counted separately", report)
		}
		skipped := report["skipped"].(object)
		if skipped[legacy] != "html" || skipped[dashboard] == "html" {
			t.Fatal("expected only the legacy page to be marked as HTML", skipped)
		}
	}
	if got := run("read", legacy)["source"]; got != html {
		t.Fatal("HTML source changed", got)
	}
	marks := run("block", "get", id, block)["block"].(object)["text"].(object)["marks"].([]any)
	if len(marks) != 1 || marks[0].(object)["mark"] != "bold" || marks[0].(object)["to"] != 3.0 {
		t.Fatal("format changed", marks)
	}
	if again := run("links"); again["links"] != 0.0 || again["unresolvedByPage"].(object)[id] != 2.0 || again["backup"] != nil || read() != want {
		t.Fatal(again)
	}
	for _, root := range []string{source, applied["backup"].(object)["folder"].(string)} {
		if root != source {
			restoreLinkKey(t, snapshot, root)
		}
		c.root = root
		if read() != old {
			t.Fatal("original or backup changed")
		}
	}
}

func TestPageLinksKeepLabelAndRefuseLockedPage(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("create", "--title", "Marked", "--no-open")["pageId"].(string)
	block := run("block", "insert", id, "--type", "paragraph", "--text", "Read the plan")["blockIds"].([]any)[0].(string)
	const origin = "http://127.0.0.1:12345"
	old := origin + "/colab/p/" + id + "#section"
	run("block", "text", id, block, "--mark", "link", "--from", "5", "--to", "13", "--value", old)
	if err := c.rewriteLinks(t.Context(), origin, filepath.Join(t.TempDir(), "backup"), false); err != nil {
		t.Fatal(err)
	}
	b := run("block", "get", id, block)["block"].(object)
	marks := b["text"].(object)["marks"].([]any)
	if b["base"] != "Read the plan" || len(marks) != 1 || marks[0].(object)["value"] != origin+"/page/"+id+"#section" || marks[0].(object)["from"] != 5.0 || marks[0].(object)["to"] != 13.0 {
		t.Fatal(b)
	}
	second := run("block", "insert", id, "--type", "paragraph", "--text", "/p/"+id)["blockIds"].([]any)[0].(string)
	c.core = filepath.Join(t.TempDir(), "core")
	script := "#!/bin/sh\ncase \"$*\" in\n\"identity show --json\") echo '{\"identity\":{\"id\":\"" + newID() + "\",\"name\":\"Writer\"}}';;\n*) exit 1;;\nesac\n"
	if err := os.WriteFile(c.core, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMT_AGENT", "1")
	run("block", "lock", id, block)
	got := run("links", "--dry-run")
	if got["skipped"].(object)[id] != "locked" || got["links"] != 0.0 || run("block", "get", id, second)["block"].(object)["base"] != "/p/"+id {
		t.Fatal(got)
	}
}

func TestPageLinksKeepInterveningMarks(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("create", "--title", "Plan", "--no-open")["pageId"].(string)
	const origin = "https://home.test"
	const middle = "/p/W-1 Plan "
	side := strings.Repeat("/p/W-1 ", 171)
	block := run("block", "insert", id, "--type", "paragraph", "--text", side+middle+side, "--no-markdown")["blockIds"].([]any)[0].(string)
	at := func(n int) string { return strconv.Itoa(len(side) + n) }
	run("block", "text", id, block, "--mark", "code", "--from", at(0), "--to", at(6))
	run("block", "text", id, block, "--mark", "link", "--from", at(7), "--to", at(11), "--value", origin+"/p/W-1")
	apply := func() object {
		t.Helper()
		buf := c.out.(*bytes.Buffer)
		buf.Reset()
		if err := c.rewriteLinks(t.Context(), origin, filepath.Join(t.TempDir(), "backup"), false); err != nil {
			t.Fatal(err)
		}
		return decoded(t, buf.Bytes())
	}
	if got := apply(); got["links"] != 343.0 {
		t.Fatal(got)
	}
	side = strings.Repeat("/page/W-1 ", 171)
	read := func() object { return run("block", "get", id, block) }
	first := read()
	text := first["block"].(object)["text"].(object)
	marks := text["marks"].([]any)
	if text["s"] != side+middle+side || len(marks) != 2 {
		t.Fatalf("lost text or marks: %v", marks)
	}
	code, link := marks[0].(object), marks[1].(object)
	if code["mark"] != "code" || code["from"] != float64(len(side)) || code["to"] != float64(len(side)+6) || link["mark"] != "link" || link["from"] != float64(len(side)+7) || link["to"] != float64(len(side)+11) || link["value"] != origin+"/page/W-1" {
		t.Fatal(marks)
	}
	if again := apply(); again["links"] != 0.0 || again["backup"] != nil || read()["revision"] != first["revision"] {
		t.Fatal(again)
	}
}

func TestPageLinksExcludeQuoteAndDiagram(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("create", "--title", "Reference", "--no-open")["pageId"].(string)
	insert := func(kind, body string) string {
		return run("block", "insert", id, "--type", kind, "--text", body, "--no-markdown")["blockIds"].([]any)[0].(string)
	}
	q := insert("quote", "See /p/W-1")
	run("block", "text", id, q, "--mark", "link", "--from", "0", "--to", "3", "--value", "https://home.test/p/W-1")
	insert("diagram", "flowchart LR\n  %% See /p/W-1\n  A --> B")
	insert("code", "See /p/W-1")
	before := run("block", "get", id, q)["revision"]
	buf := c.out.(*bytes.Buffer)
	buf.Reset()
	if err := c.rewriteLinks(t.Context(), "https://home.test", filepath.Join(t.TempDir(), "backup"), false); err != nil {
		t.Fatal(err)
	}
	if got := decoded(t, buf.Bytes()); got["links"] != 0.0 || got["backup"] != nil || run("block", "get", id, q)["revision"] != before {
		t.Fatal(got)
	}
}

// The page store deliberately keeps its key outside the backup.
func restoreLinkKey(t *testing.T, snapshot *serve.BackupReport, root string) {
	t.Helper()
	if snapshot.KeyFile == "" {
		return
	}
	key, err := os.ReadFile(snapshot.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(root+".keys", 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(root+".keys", filepath.Base(snapshot.KeyFile)), key, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestPageLinksStopOnConflictAndRetry(t *testing.T) {
	c, run := testLocalCommand(t)
	const old = "/colab/short/W-1"
	const updated = "/page/W-1"
	ids := []string{}
	blocks := []string{}
	read := func(i int) object { return run("block", "get", ids[i], blocks[i]) }
	body := func(i int) string { return read(i)["block"].(object)["base"].(string) }
	var edits []linkEdit
	for _, title := range []string{"First", "Second"} {
		id := run("create", "--title", title, "--no-open")["pageId"].(string)
		block := run("block", "insert", id, "--type", "paragraph", "--text", old)["blockIds"].([]any)[0].(string)
		ids = append(ids, id)
		blocks = append(blocks, block)
		before := read(len(edits))
		edit := linkEdit{id: id, revision: before["revision"].(string)}
		targets := linkSpace{numbers: map[string]int{"W-1": 1}}
		if err := edit.text(targets, block, "", before["block"].(object)["text"].(object)); err != nil {
			t.Fatal(err)
		}
		edits = append(edits, edit)
	}
	folder := filepath.Join(t.TempDir(), "before")
	snapshot, err := serve.Backup(t.Context(), c.root, c.exe, c.core, folder)
	if err != nil {
		t.Fatal(err)
	}
	// The second page changes after the backup but before its revision-checked edit.
	run("block", "text", ids[1], blocks[1], "--find", old, "--replace", "Keep this "+old)
	later := read(1)["revision"]
	n, err := c.applyLinkEdits(t.Context(), edits, folder)
	if !errors.Is(err, colabstore.ErrConflict) || n != 1 || !strings.Contains(err.Error(), folder) || !strings.Contains(err.Error(), ids[1]) {
		t.Fatal(n, err)
	}
	if body(0) != updated || body(1) != "Keep this "+old || read(1)["revision"] != later {
		t.Fatal("stale edit overwrote the second page")
	}
	first := read(0)["revision"]
	buf := c.out.(*bytes.Buffer)
	buf.Reset()
	if err := c.rewriteLinks(t.Context(), "", filepath.Join(t.TempDir(), "retry"), false); err != nil {
		t.Fatal(err)
	}
	result := decoded(t, buf.Bytes())
	if result["links"] != 1.0 || result["pages"] != 1.0 || read(0)["revision"] != first || body(1) != "Keep this "+updated {
		t.Fatal(result)
	}
	if preview := run("links", "--dry-run"); preview["links"] != 0.0 {
		t.Fatal(preview)
	}
	restoreLinkKey(t, snapshot, folder)
	c.root = folder
	if body(0) != old || body(1) != old {
		t.Fatal("original backup no longer contains both original links")
	}
}

func TestPageLinksOnlySubmitAddressSpans(t *testing.T) {
	s := linkSpace{numbers: map[string]int{"W-1": 1}}
	var edit linkEdit
	if err := edit.text(s, "a", "", object{"s": "✓ /p/W-1 & /p/W-1#note"}); err != nil {
		t.Fatal(err)
	}
	if len(edit.ops) != 2 {
		t.Fatalf("wanted two address edits, got %v", edit.ops)
	}
	for i, at := range []uint64{11, 2} {
		op := edit.ops[i].(object)
		r, _ := op["replace"].(object)
		if len(op) != 3 || r["at"] != at || r["find"] != "/p/W-1" || r["with"] != "/page/W-1" {
			t.Fatal(op)
		}
	}
}
