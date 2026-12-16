package colabcmd

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// page check validates reference grammar alone; with --page, references to
// files the page does not have are reported on their lines. A write prints
// the same findings as warnings, adds the large-patch advice for a whole
// rewrite, and under --strict refuses before anything is written.
func TestPageCheckAndPatchReportUnresolvedReferences(t *testing.T) {
	c, run := testLocalCommand(t)
	c.stdin = strings.NewReader("<h1>References</h1>")
	id := run("page", "create", "--html", "--reason", "Refs", "--layout", "column", "--title", "Refs", "--file", "-", "--no-open")["pageId"].(string)
	source := "<p>intro</p>\n<img src=\"colab-attachment:0123abcd\" alt=\"prefix\">\n<img src=\"colab-attachment:10000000-0000-4000-8000-000000000999\" alt=\"full\">\n"
	file := filepath.Join(t.TempDir(), "refs.html")
	if err := os.WriteFile(file, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	if out := run("page", "check", file); out["ok"] != true || out["format"] != "tmt-colab-page-check" {
		t.Fatal(out)
	}
	lines := func(err error) [][2]any {
		t.Helper()
		var refused *checkRefusal
		if !errors.As(err, &refused) || refused.code != "COLAB_PAGE_CHECK" {
			t.Fatal(err)
		}
		var got [][2]any
		for _, f := range refused.report["findings"].([]object) {
			got = append(got, [2]any{f["code"], f["line"]})
		}
		return got
	}
	want := fmt.Sprint([][2]any{{"attachment-ref-unresolved", 2}, {"attachment-ref-unresolved", 3}})
	if got := lines(c.local(t.Context(), []string{"check", file, "--page", id})); fmt.Sprint(got) != want {
		t.Fatal(got)
	}
	// A new page has no attachments: create --strict refuses the same two.
	c.stdin = strings.NewReader(source)
	if got := lines(c.local(t.Context(), []string{"page", "create", "--html", "--reason", "Refs", "--layout", "column", "--title", "Strict", "--file", "-", "--no-open", "--strict"})); fmt.Sprint(got) != want {
		t.Fatal(got)
	}
	base := "<h1>References</h1>"
	patch := func(strict bool) []string {
		args := []string{"patch", id, "--lines", "1:1", "--range-sha256", fmt.Sprintf("%x", sha256.Sum256([]byte(base))), "--file", "-"}
		if strict {
			args = append(args, "--strict")
		}
		c.stdin = strings.NewReader(source)
		return args
	}
	before := run("page", "read", id)
	if got := lines(c.local(t.Context(), patch(true))); fmt.Sprint(got) != want {
		t.Fatal(got)
	}
	if after := run("page", "read", id); after["revision"] != before["revision"] {
		t.Fatal("a strict refusal wrote", after["revision"])
	}
	written := run(patch(false)...)
	var codes []any
	for _, w := range written["warnings"].([]any) {
		codes = append(codes, w.(object)["code"])
	}
	if fmt.Sprint(codes) != "[attachment-ref-unresolved attachment-ref-unresolved large-patch]" {
		t.Fatal(written["warnings"])
	}
}

// page creator sets the creator new question drafts name.
func TestPageCreatorSetsTheCreator(t *testing.T) {
	c, run := testLocalCommand(t)
	c.stdin = strings.NewReader("<p>Creator</p>")
	id := run("page", "create", "--html", "--reason", "Creator", "--layout", "column", "--title", "Creator", "--file", "-", "--no-open")["pageId"].(string)
	const agent = "10000000-0000-4000-8000-000000000777"
	if out := run("page", "creator", id, agent); out["changed"] != true {
		t.Fatal(out)
	}
	creator, _ := run("page", "read", id)["creator"].(object)
	if a, _ := creator["agent"].(object); a["id"] != agent {
		t.Fatal(creator)
	}
}
