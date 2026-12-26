package colabcmd

import (
	"crypto/sha256"
	"crypto/sha3"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCapacityRecoveryAndReclaimKeepThePageEditable(t *testing.T) {
	c, run := testLocalCommand(t)
	c.stdin = strings.NewReader("<p>First source.</p>")
	id := run("page", "create", "--html", "--reason", "Capacity", "--layout", "column", "--title", "Audit", "--file", "-", "--no-open")["pageId"].(string)
	source := "<p>First source.</p>"
	replace := func(next string) object {
		t.Helper()
		lines := strings.Count(source, "\n") + 1
		c.stdin = strings.NewReader(next)
		out := run("page", "patch", id, "--lines", fmt.Sprintf("1:%d", lines), "--range-sha256", fmt.Sprintf("%x", sha256.Sum256([]byte(source))), "--file", "-")
		source = next
		return out
	}
	write := func(next string) error {
		t.Helper()
		lines := strings.Count(source, "\n") + 1
		c.stdin = strings.NewReader(next)
		return c.local(t.Context(), []string{"page", "patch", id, "--lines", fmt.Sprintf("1:%d", lines), "--range-sha256", fmt.Sprintf("%x", sha256.Sum256([]byte(source))), "--file", "-"})
	}
	// Compaction frees old text by itself unless something depends on it. Pin a
	// content checkpoint, so the page keeps its history and fills.
	db, err := sql.Open("sqlite", filepath.Join(c.root, "colab", "space.db")+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	pin := func(pinned bool) int64 {
		t.Helper()
		result, err := db.Exec("UPDATE checkpoints SET pinned=?1 WHERE page=?2 AND namespace='content' AND payload IS NOT NULL", pinned, id)
		if err != nil {
			t.Fatal(err)
		}
		n, err := result.RowsAffected()
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	// A page that was synced to the retired cloud recovers like any other.
	for _, record := range []string{"INSERT INTO cloud_page_rows VALUES (?,'1',0)", "INSERT INTO cloud_publications VALUES (?,'1','writer',zeroblob(32),'owner','1','1')"} {
		if _, err := db.Exec(record, id); err != nil {
			t.Fatal(err)
		}
	}
	revision := func(n int) string {
		payload := sha3.SumSHAKE256([]byte(fmt.Sprint(n)), 337_500)
		return fmt.Sprintf("<p>Capacity fixture revision %d</p><pre>%s</pre>", n, base64.StdEncoding.EncodeToString(payload))
	}
	full, held := "", false
	for n := 0; n < 20 && full == ""; n++ {
		next := revision(n)
		if err := write(next); held && errors.Is(err, page.ErrCompressedCapacity) {
			full = next
			break
		} else if err != nil {
			t.Fatal("a full page that keeps its history", err)
		}
		source, held = next, held || pin(true) > 0
	}
	if full == "" {
		t.Fatal("the page never filled")
	}
	if blocked, _ := run("page", "reclaim", id, "--dry-run")["historyPreview"].(object)["blocked"].(string); !strings.Contains(blocked, "is pinned") {
		t.Fatal("preview", blocked)
	}
	pin(false)
	if replace(full)["historyReclaimedAtMs"] == nil {
		t.Fatal("a write past the page limit did not recover")
	}
	// From here the page frees its own old text and stays under the limit.
	for n := range 20 {
		if replace(revision(100 + n))["historyReclaimedAtMs"] != nil {
			t.Fatal("rewrites reached the limit again")
		}
	}
	if got := run("page", "read", id)["source"]; got != source {
		t.Fatal("source changed")
	}
	listed := false
	for _, row := range run("ls")["pages"].([]any) {
		listed = listed || row.(object)["pageId"] == id && row.(object)["historyReclaimedAtMs"] != nil
	}
	if !listed {
		t.Fatal("no dated audit in the page list")
	}
	if next := replace(source + "<p>The next save works.</p>"); next["count"].(float64) < 1 || next["seq"] == nil || next["envelopeHash"] == nil || next["streamId"] == nil {
		t.Fatal("publication receipt", next)
	}
	// Hold one replaced revision behind the page, so a discard has it to free.
	// It does not compress, so it frees at least the bytes it was made from.
	if pin(true) == 0 {
		t.Fatal("nothing to pin")
	}
	replace(revision(200))
	pin(false)
	if err := c.local(t.Context(), []string{"page", "reclaim", id, "--discard-content-history"}); err == nil || err.Error() != "COLAB_CONFIRMATION_REQUIRED" {
		t.Fatal(err)
	}
	report := run("page", "reclaim", id, "--discard-content-history", "--yes")
	if report["page"] != id || report["freedGzipBytes"].(float64) < 337_500 {
		t.Fatal(report)
	}
	// Nothing is left to discard, so the next one is refused.
	if err := c.local(t.Context(), []string{"page", "reclaim", id, "--discard-content-history", "--yes"}); !errors.Is(err, page.ErrNoHistory) {
		t.Fatal(err)
	}
	if got := run("page", "read", id)["source"]; got != source {
		t.Fatal("reclaim changed the source")
	}
}

func TestAWriteThePageMovedUnderIsRefusedAsStale(t *testing.T) {
	c, run := testLocalCommand(t)
	c.stdin = strings.NewReader("<p>Base.</p>")
	id := run("page", "create", "--html", "--layout", "column", "--reason", "Stale", "--title", "Stale", "--file", "-", "--no-open")["pageId"].(string)
	ctx := t.Context()
	_, err := serve.Publish(ctx, c.root, c.exe, id, func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
		first, err := o.PrepareContent(ctx, v, w, newID(), colabdecoder.ContentEdit{Source: "<p>First.</p>"})
		if err != nil {
			return nil, err
		}
		// A competing write commits from the same base before this one.
		competing, err := o.PrepareContent(ctx, v, w, newID(), colabdecoder.ContentEdit{Source: "<p>Competing.</p>"})
		if err == nil {
			_, _, err = o.Commit(ctx, competing)
		}
		return first, err
	})
	if !errors.Is(err, serve.ErrStaleBase) {
		t.Fatalf("stale write: %v", err)
	}
	if got := run("page", "read", id)["source"]; got != "<p>Competing.</p>" {
		t.Fatal("stale write landed", got)
	}
}

func TestPageCreateOpenLaunchesThroughTheRunningDoor(t *testing.T) {
	c, run := testLocalCommand(t)
	c.core = filepath.Join(t.TempDir(), "fixture-core")
	origin := pageDoorFixture(t, http.StatusOK)
	launched := c.core + ".launched"
	if err := os.WriteFile(c.core, []byte(`#!/bin/sh
case "$1 $2" in
 "remote status") echo '{"running":true,"origin":"`+origin+`","path":"/r/abcdefghijklmnop","machineId":"55555555-5555-4555-8555-555555555555"}' ;;
 "remote members") echo '{"members":[],"nextCursor":null}' ;;
 "remote launch") echo "$3" > "`+launched+`"; echo '{"version":1,"link":"`+origin+`/remote/pair#auto=x","state":"opened","opened":true}' ;;
 *) exit 1 ;;
esac
`), 0o700); err != nil {
		t.Fatal(err)
	}
	c.stdin = strings.NewReader("<p>Open me.</p>")
	out := run("page", "create", "--html", "--reason", "Open", "--layout", "column", "--title", "Opened", "--file", "-", "--open")
	if out["opened"] != true || out["shortLink"] != origin+out["path"].(string) {
		t.Fatal(out)
	}
	if got, err := os.ReadFile(launched); err != nil || strings.TrimSpace(string(got)) != out["path"] {
		t.Fatal("launch target", string(got), err)
	}
	// A page with no discussion lists an empty thread array, not null.
	if threads, ok := run("threads", out["pageId"].(string))["threads"].([]any); !ok || len(threads) != 0 {
		t.Fatal("threads", threads)
	}
	if err := c.local(t.Context(), []string{"page", "create", "--title", "Both", "--open", "--no-open"}); err == nil {
		t.Fatal("--open with --no-open")
	}
}

func TestAnUndrawableDiagramIsRefusedWithItsFinding(t *testing.T) {
	c, run := testLocalCommand(t)
	id := run("page", "create", "--title", "Diagrams", "--no-open")["pageId"].(string)
	run("block", "insert", id, "--type", "diagram", "--text", "flowchart LR\n  A --> B")
	err := c.local(t.Context(), []string{"block", "insert", id, "--type", "diagram", "--text", "pie\n  \"A\": 1"})
	var refused *colabschema.DiagramRefused
	if !errors.As(err, &refused) || refused.Findings[0].Code != "diagram-kind" {
		t.Fatal(err)
	}
}

func TestOpenDescribesALaunchInRustsWords(t *testing.T) {
	if row, warning := described("http://x/page/1", nil); row != "opened in your browser: http://x/page/1" || warning != "" {
		t.Fatal(row, warning)
	}
	if row, warning := described("http://x/page/1", errors.New("no opener.\ndetail")); row != "http://x/page/1" || warning != "Could not open the browser. no opener. Open the link above yourself" {
		t.Fatal(row, warning)
	}
}

func TestReadLiteralContextFeedsAnExactRangePatch(t *testing.T) {
	c, run := testLocalCommand(t)
	const source = "head\r\nélan\nmiddle\nélan\ntail\n"
	c.stdin = strings.NewReader(source)
	id := run("page", "create", "--html", "--reason", "Review", "--layout", "column", "--title", "Example", "--file", "-", "--no-open")["pageId"].(string)
	found := run("page", "read", id, "--grep", "élan", "--context", "1")
	blocks := found["blocks"].([]any)
	if len(blocks) != 1 || found["matches"] != float64(2) || found["source"] != nil || blocks[0].(object)["source"] != source {
		t.Fatal(found)
	}
	match := run("page", "read", id, "--grep", "middle\nélan")["blocks"].([]any)[0].(object)
	slice := run("page", "read", id, "--lines", "3:4")
	const selected = "middle\nélan\n"
	if slice["source"] != selected || match["lineStart"] != float64(3) || match["lineEnd"] != float64(4) || match["rangeSha256"] != slice["rangeSha256"] || slice["rangeSha256"] != fmt.Sprintf("%x", sha256.Sum256([]byte(selected))) {
		t.Fatal(match, slice)
	}
	if literal := run("page", "read", id, "--grep", ".*"); literal["matches"] != float64(0) || len(literal["blocks"].([]any)) != 0 {
		t.Fatal(literal)
	}
	c.stdin = strings.NewReader("changed\n")
	run("page", "patch", id, "--lines", "3:4", "--range-sha256", slice["rangeSha256"].(string), "--file", "-")
	if got := run("page", "read", id)["source"]; got != "head\r\nélan\nchanged\ntail\n" {
		t.Fatal(got)
	}
}

func TestSourceSearchRefusesInvalidAndExcessiveRequests(t *testing.T) {
	for _, args := range [][]string{{"--grep", ""}, {"--context", "1"}, {"--grep", "x", "--context", "1001"}, {"--lines", "1:2", "--grep", "x"}, {"--grep", strings.Repeat("x", 4097)}} {
		if _, err := parseReadSelection(args); err == nil {
			t.Fatal(args)
		}
	}
	if _, _, err := (readSelection{pattern: "a"}).blocks(strings.Repeat("a", 1001)); !errors.Is(err, errReadLimit) {
		t.Fatal(err)
	}
}

func TestLayoutPreservesHTMLAndChecksRevision(t *testing.T) {
	c, run := testLocalCommand(t)
	const source = "<h1>Outline</h1>\n"
	c.stdin = strings.NewReader(source)
	created := run("page", "create", "--html", "--title", "Plan", "--file", "-", "--layout", "column", "--reason", "Custom table", "--no-open")
	id := created["pageId"].(string)
	read := func() object { return run("page", "read", id) }
	before := read()
	if created["layoutReason"] != nil || before["meta"].(object)["layoutReason"] != nil {
		t.Fatal(created)
	}
	canvas := run("page", "layout", id[:8], "canvas", "--reason", "  Board  ", "--expected-revision", before["revision"].(string))
	if canvas["pageId"] != id || canvas["layoutReason"] != "Board" || canvas["changed"] != true || canvas["revision"] == before["revision"] {
		t.Fatal(canvas)
	}
	stored := read()
	if meta := stored["meta"].(object); stored["source"] != source || meta["layout"] != "canvas" || meta["layoutReason"] != "Board" || stored["revision"] != canvas["revision"] {
		t.Fatal(stored)
	}
	if same := run("page", "layout", id, "canvas", "--reason=Board"); same["revision"] != canvas["revision"] || same["changed"] != false {
		t.Fatal(same)
	}
	for _, args := range [][]string{{"canvas"}, {"canvas", "--reason", "x\ny"}, {"canvas", "--reason", strings.Repeat("é", 513)}, {"full", "--reason", ""}, {"column", "--reason", "Board"}, {"other"}, {"full", "--expected-revision", "bad"}} {
		if err := c.local(t.Context(), append([]string{"page", "layout", id}, args...)); !errors.Is(err, errInputInvalid) {
			t.Fatal(args, err)
		}
	}
	if err := c.local(t.Context(), []string{"page", "layout", id, "canvas", "--reason", "Board", "--expected-revision", before["revision"].(string)}); err == nil || err.Error() != "COLAB_STALE_BASE" {
		t.Fatal(err)
	}
	if read()["revision"] != canvas["revision"] {
		t.Fatal("refusal changed revision")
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
	full := run("page", "layout", id, "full", "--expected-revision="+canvas["revision"].(string))
	after := read()
	if meta := after["meta"].(object); full["changed"] != true || after["source"] != source || meta["layout"] != "full" || meta["layoutReason"] != nil || after["revision"] != full["revision"] {
		t.Fatal(full, after)
	}
	if compact := run("page", "compact", id[:8]); compact["pageId"] != id || read()["source"] != source {
		t.Fatal(compact)
	}
}

func TestPageWriteRefusesBeforeInput(t *testing.T) {
	c, run := testLocalCommand(t)
	input := strings.NewReader("never read")
	c.stdin = input
	for _, kind := range []string{"canvas", "full", "column"} {
		err := c.local(t.Context(), []string{"page", "create", "--title", "Refused", "--html", "--layout", kind, "--file", "-"})
		if !errors.Is(err, errInputInvalid) || !strings.Contains(err.Error(), "--reason") {
			t.Fatal(kind, err)
		}
	}
	id := run("page", "create", "--title", "Notes", "--no-open")["pageId"].(string)
	before := run("page", "read", id)["revision"].(string)
	for _, file := range []string{"-", filepath.Join(t.TempDir(), "absent")} {
		err := c.local(t.Context(), []string{"page", "write", id[:8], "--file", file, "--strict", "--expected-revision", before})
		if !errors.Is(err, errInputInvalid) || !strings.Contains(err.Error(), "tmt colab page patch") {
			t.Fatal(err)
		}
	}
	if err := c.local(t.Context(), []string{"page", "write", newID(), "--file=-"}); err == nil || err.Error() != "COLAB_PAGE_NOT_FOUND" {
		t.Fatal(err)
	}
	if err := c.local(t.Context(), []string{"page", "layout", id, "column"}); err == nil || err.Error() != "COLAB_STRUCTURED_PAGE" {
		t.Fatal(err)
	}
	if input.Len() != len("never read") || run("page", "read", id)["revision"] != before {
		t.Fatal("refusal consumed input or wrote the page")
	}
}

func TestPageEnumsBeforePublication(t *testing.T) {
	c, run := testLocalCommand(t)
	id := newID()
	for _, args := range [][]string{{"page", "state", id, "open"}, {"page", "state", id, " done "}, {"page", "set", id, "--priority", "urgent"}, {"page", "set", id, "--priority", " high "}} {
		if err := c.local(t.Context(), args); !errors.Is(err, errInputInvalid) {
			t.Fatal(args, err)
		}
	}
	id = run("page", "create", "--title", "Roadmap", "--no-open")["pageId"].(string)
	run("page", "state", id[:8], "in-progress")
	run("page", "set", id[:8], "--priority", "low")
	if meta := run("page", "read", id)["meta"].(object); meta["pageState"] != "in-progress" || meta["priority"] != "low" {
		t.Fatal(meta)
	}
}

func TestReadOutPublishesPrivateSource(t *testing.T) {
	c, run := testLocalCommand(t)
	const source = "<p>First</p>\r\n<p>界</p>\r\n<p>Last</p>"
	c.stdin = strings.NewReader(source)
	id := run("page", "create", "--html", "--layout", "column", "--reason", "Plan", "--title", "Private", "--file", "-", "--no-open")["pageId"].(string)
	rev := run("page", "read", id)["revision"]
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	full, part := filepath.Join(dir, "full.html"), filepath.Join(dir, "part.html")
	check := func(got object, path, want string) {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatal(info, err)
		}
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want || got["pageId"] != id || got["revision"] != rev || got["source"] != nil || got["path"] != path || got["bytes"] != float64(len(want)) || got["sha256"] != fmt.Sprintf("%x", sha256.Sum256(data)) {
			t.Fatal(got, string(data), err)
		}
	}
	check(run("page", "read", id[:8], "--out", full), full, source)
	rangeRead := run("page", "read", id, "--lines=2:3", "--out="+part)
	check(rangeRead, part, "<p>界</p>\r\n<p>Last</p>")
	if rangeRead["lineStart"] != float64(2) || rangeRead["lineEnd"] != float64(3) || rangeRead["rangeSha256"] != rangeRead["sha256"] {
		t.Fatal(rangeRead)
	}
	link := filepath.Join(dir, "symlink")
	if err := os.Symlink(full, link); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"--out", full, "--lines", "1:1"}, {"--out", link}, {"--out", dir + "/../" + filepath.Base(dir) + "/bad"},
		{"--out", dir + "/"}, {"--out", dir + "/."}, {"--out", dir + "/bad", "--grep", "界"},
		{"--out", dir + "/bad", "--lines", "8:9"}, {"--out", dir + "/bad", "--out", dir + "/more"},
	} {
		if err := c.local(t.Context(), append([]string{"page", "read", id}, args...)); err == nil {
			t.Fatal(args)
		}
	}
	if got, err := os.ReadFile(link); err != nil || string(got) != source {
		t.Fatal(string(got), err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 3 {
		t.Fatal(entries, err)
	}
	var stdout, stderr strings.Builder
	c.json, c.out, c.stderr = false, &stdout, &stderr
	human := filepath.Join(dir, "human")
	if err := c.local(t.Context(), []string{"page", "read", id, "--out", human}); err != nil {
		t.Fatal(err)
	}
	if stdout.String() != human+"\n" || !strings.Contains(stderr.String(), exportDisclosure) || !strings.Contains(stderr.String(), rev.(string)) {
		t.Fatal(stdout.String(), stderr.String())
	}
	if err := c.local(t.Context(), []string{"page", "read", id, "--out", human}); !errors.Is(err, page.ErrSourcePublication) || !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
}

// Over SSH the browser of this computer is not the person's (#8970).
func TestOpenOverSSHPrintsTheLinkInsteadOfOpeningABrowser(t *testing.T) {
	c, run := testLocalCommand(t)
	c.core = filepath.Join(t.TempDir(), "fixture-core")
	origin := pageDoorFixture(t, http.StatusOK)
	launched := c.core + ".launched"
	if err := os.WriteFile(c.core, []byte(`#!/bin/sh
case "$1 $2" in
 "remote status") echo '{"running":true,"origin":"`+origin+`","path":"/r/abcdefghijklmnop","machineId":"55555555-5555-4555-8555-555555555555"}' ;;
 "remote launch") echo "$3" > "`+launched+`"; echo '{"version":1,"link":"`+origin+`/remote/pair#auto=x","state":"opened","opened":true}' ;;
 *) exit 1 ;;
esac
`), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"TMT_AGENT", "SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY", "DISPLAY", "WAYLAND_DISPLAY"} {
		t.Setenv(name, "")
	}
	run("page", "create", "--title", "Space", "--no-open")
	lock, err := colabstore.AcquireServeLock(c.root)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	var out strings.Builder
	c.out, c.json = &out, false
	link := origin + "/page/"
	for _, x := range []struct {
		name  string
		env   map[string]string
		args  []string
		opens bool
	}{
		{"at this computer", nil, nil, true},
		{"over SSH", map[string]string{"SSH_CONNECTION": "192.0.2.1 5000 192.0.2.2 22"}, nil, false},
		{"over SSH, asked for", map[string]string{"SSH_TTY": "/dev/ttys001"}, []string{"--open"}, true},
		{"over SSH with a display", map[string]string{"SSH_TTY": "/dev/pts/1", "DISPLAY": "localhost:10.0"}, nil, true},
	} {
		t.Run(x.name, func(t *testing.T) {
			for name, value := range x.env {
				t.Setenv(name, value)
			}
			out.Reset()
			os.Remove(launched)
			if err := c.open(t.Context(), x.args); err != nil {
				t.Fatal(err)
			}
			_, missing := os.Stat(launched)
			first, _, _ := strings.Cut(out.String(), "\n")
			if (missing == nil) != x.opens || x.opens && first != "opened in your browser: "+link || !x.opens && first != link {
				t.Fatalf("launched %v, printed %q", missing == nil, out.String())
			}
		})
	}
	if help := overSSH("http://127.0.0.1:8888"); !strings.Contains(help, "ssh -N -L 8888:127.0.0.1:8888 HOST\n") || !strings.Contains(help, "tmt remote pair") {
		t.Fatal(help)
	}
}

func pageDoorFixture(t *testing.T, status int) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "HEAD" || r.RequestURI != "/page/" {
			t.Errorf("unexpected probe %s %s", r.Method, r.RequestURI)
		}
		if status == http.StatusFound {
			w.Header().Set("Location", "/unexpected")
		}
		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)
	return server.URL
}
func TestPageAddressFollowsTheRunningDoor(t *testing.T) {
	for _, tc := range []struct {
		status        int
		home, address string
	}{
		{200, "/page/", "/page/W-116"},
		{404, "/colab/", "/colab/p/12345678"},
		{302, "/colab/", "/colab/p/12345678"},
	} {
		home := pageHome(t.Context(), pageDoorFixture(t, tc.status))
		if home != tc.home || pageAddress(home, "12345678", "W-116") != tc.address {
			t.Errorf("door %d: %s", tc.status, home)
		}
	}
}
