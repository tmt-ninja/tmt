package colabcmd

import (
	"encoding/json"
	"strings"
	"testing"
)

// After a large write a serve joins the page's stored changes. The page then
// moves and its revision stays, so a change that names it still goes through
// (#9241). A revision that is no longer the page's is refused as before.
func TestAChangeAtTheRevisionThatALargeWriteReturnedIsTaken(t *testing.T) {
	t.Run("page title", func(t *testing.T) {
		c, run := testLocalCommand(t)
		id := run("page", "create", "--structured", "--title", "Blocks", "--no-open")["pageId"].(string)
		serveLocalCommand(t, c)
		for round := range 4 {
			ops := []object{}
			for range 3 {
				ops = append(ops, object{"op": "insert", "id": newID(), "type": "paragraph", "props": object{}, "text": strings.Repeat("word ", 9<<10)})
			}
			raw, err := json.Marshal(object{"ops": ops})
			if err != nil {
				t.Fatal(err)
			}
			c.stdin = strings.NewReader(string(raw))
			revision := run("block", "batch", id, "--file", "-")["revision"].(string)
			run("page", "title", id, "Blocks "+newID(), "--expected-revision", revision)
			refusedAt(t, c, round, "page", "title", id, "Late", "--expected-revision", revision)
		}
	})
	t.Run("page layout", func(t *testing.T) {
		c, run := testLocalCommand(t)
		id, write := largeSource(t, c, run)
		for round := range 4 {
			_, revision := write()
			kinds := []string{"column", "full"}
			run("page", "layout", id, kinds[round%2], "--expected-revision", revision)
			refusedAt(t, c, round, "page", "layout", id, kinds[1-round%2], "--expected-revision", revision)
		}
	})
	t.Run("page patch", func(t *testing.T) {
		c, run := testLocalCommand(t)
		id, write := largeSource(t, c, run)
		for round := range 4 {
			mark, revision := write()
			next := newID()
			run("page", "patch", id, "--find", mark, "--replace", next, "--expected-revision", revision)
			refusedAt(t, c, round, "page", "patch", id, "--find", next, "--replace", "Late", "--expected-revision", revision)
			run("page", "patch", id, "--find", next, "--replace", mark)
		}
	})
}

// largeSource serves an HTML page. Each write replaces its whole text and
// returns a mark that is in it once, with the revision.
func largeSource(t *testing.T, c *command, run func(...string) object) (string, func() (string, string)) {
	t.Helper()
	source := "<p>Small</p>"
	c.stdin = strings.NewReader(source)
	id := run("page", "create", "--html", "--layout", "full", "--reason", "Large source", "--title", "Source", "--file", "-", "--no-open")["pageId"].(string)
	serveLocalCommand(t, c)
	return id, func() (string, string) {
		t.Helper()
		mark := newID()
		next := "<p>" + mark + strings.Repeat("word ", 40<<10) + "</p>"
		c.stdin = strings.NewReader("@@ -1 +1 @@\n-" + source + "\n\\ No newline at end of file\n+" + next + "\n\\ No newline at end of file\n")
		source = next
		return mark, run("page", "patch", id, "--diff", "-")["revision"].(string)
	}
}

func refusedAt(t *testing.T, c *command, round int, args ...string) {
	t.Helper()
	err := c.local(t.Context(), args)
	if code, _ := c.refusal(args, err); err == nil || code != "COLAB_STALE_BASE" {
		t.Fatal(round, "a change at an older revision was taken", err)
	}
}
