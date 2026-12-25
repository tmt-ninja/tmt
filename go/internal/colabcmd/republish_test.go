package colabcmd

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// After a large write a serve joins the page's stored changes. The page then
// moves and its revision stays, so a change that names it still goes through
// (#9241). A revision that is no longer the page's is refused as before.
func TestAChangeAtTheRevisionThatALargeWriteReturnedIsTaken(t *testing.T) {
	c, run := testLocalCommand(t)
	c.stdin = strings.NewReader("<p>Small</p>")
	html := run("page", "create", "--html", "--layout", "full", "--title", "Source", "--file", "-", "--no-open")["pageId"].(string)
	id := run("page", "create", "--structured", "--title", "Blocks", "--no-open")["pageId"].(string)
	serveLocalCommand(t, c)
	batch := func() string {
		t.Helper()
		ops := []object{}
		for range 3 {
			ops = append(ops, object{"op": "insert", "id": newID(), "parentId": nil, "afterId": nil, "type": "paragraph", "props": object{}, "text": strings.Repeat("word ", 9<<10)})
		}
		raw, err := json.Marshal(object{"ops": ops})
		if err != nil {
			t.Fatal(err)
		}
		c.stdin = strings.NewReader(string(raw))
		return run("block", "batch", id, "--file", "-")["revision"].(string)
	}
	source := "<p>Small</p>"
	write := func() string {
		t.Helper()
		next := "<p>" + newID() + strings.Repeat("word ", 40<<10) + "</p>"
		c.stdin = strings.NewReader("@@ -1 +1 @@\n-" + source + "\n\\ No newline at end of file\n+" + next + "\n\\ No newline at end of file\n")
		source = next
		return run("page", "patch", html, "--diff", "-")["revision"].(string)
	}
	for round := range 4 {
		old := batch()
		run("page", "title", id, "Blocks "+newID(), "--expected-revision", old)
		if err := c.local(t.Context(), []string{"page", "title", id, "Late", "--expected-revision", old}); !errors.Is(err, colabstore.ErrConflict) {
			t.Fatal(round, "a change at an older revision was taken", err)
		}
		old = write()
		run("page", "layout", html, []string{"column", "full"}[round%2], "--expected-revision", old)
		if err := c.local(t.Context(), []string{"page", "layout", html, []string{"full", "column"}[round%2], "--expected-revision", old}); err == nil || err.Error() != "COLAB_STALE_BASE" {
			t.Fatal(round, "a layout at an older revision was taken", err)
		}
		old = write()
		first, _, _ := strings.Cut(source, "word")
		next := "<p>" + newID()
		run("page", "patch", html, "--find", first, "--replace", next, "--expected-revision", old)
		source = strings.Replace(source, first, next, 1)
		if err := c.local(t.Context(), []string{"page", "patch", html, "--find", next, "--replace", "<p>Late", "--expected-revision", old}); !errors.Is(err, colabstore.ErrConflict) {
			t.Fatal(round, "a patch at an older revision was taken", err)
		}
		if run("page", "read", html)["source"] != source {
			t.Fatal(round, "the page is not what the patches wrote")
		}
	}
}
