package colabcmd

import (
	"encoding/json"
	"strings"
	"testing"
)

// After a large write the page's stored changes are combined, which moves the
// page on. The write returns the revision from after it, so the next change
// can name it (#9241). An older revision is refused as before.
func TestALargeWriteReturnsTheRevisionThatTheNextChangeNames(t *testing.T) {
	for _, serving := range []bool{true, false} {
		name := "offline"
		if serving {
			name = "serving"
		}
		t.Run(name, func(t *testing.T) {
			c, run := testLocalCommand(t)
			blocks := run("page", "create", "--structured", "--title", "Blocks", "--no-open")["pageId"].(string)
			source := "<p>Small</p>"
			c.stdin = strings.NewReader(source)
			html := run("page", "create", "--html", "--layout", "full", "--reason", "Large source", "--title", "Source", "--file", "-", "--no-open")["pageId"].(string)
			if serving {
				serveLocalCommand(t, c)
			}
			// changeAt makes a change at the revision that a write returned, and
			// then finds that revision refused.
			changeAt := func(id string, revision any, change, late []string) {
				t.Helper()
				if now := run("page", "read", id)["revision"]; now != revision {
					t.Errorf("the write returned %v and the page is at %v", revision, now)
					return
				}
				run(append(change, "--expected-revision", revision.(string))...)
				late = append(late, "--expected-revision", revision.(string))
				err := c.local(t.Context(), late)
				if code, _ := c.refusal(late, err); err == nil || code != "COLAB_STALE_BASE" {
					t.Error("a change at an older revision was taken", err)
				}
			}

			ops := []object{}
			for range 25 {
				ops = append(ops, object{"op": "insert", "type": "paragraph", "text": strings.Repeat("a", 45<<10)})
			}
			raw, err := json.Marshal(object{"ops": ops})
			if err != nil {
				t.Fatal(err)
			}
			c.stdin = strings.NewReader(string(raw))
			batch := run("block", "batch", blocks, "--file", "-")
			changeAt(blocks, batch["revision"], []string{"page", "title", blocks, "Next"}, []string{"page", "title", blocks, "Late"})

			mark := newID()
			next := "<p>" + mark + strings.Repeat("a", 1100<<10) + "</p>"
			c.stdin = strings.NewReader("@@ -1 +1 @@\n-" + source + "\n\\ No newline at end of file\n+" + next + "\n\\ No newline at end of file\n")
			patch := run("page", "patch", html, "--diff", "-")
			changeAt(html, patch["revision"], []string{"page", "patch", html, "--find", mark, "--replace", "Next"}, []string{"page", "layout", html, "column"})
		})
	}
}
