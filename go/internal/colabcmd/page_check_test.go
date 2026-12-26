package colabcmd

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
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

// page creator and page set --owner lead to the same agent.
func TestPageCreatorSetsTheOwner(t *testing.T) {
	c, run := testLocalCommand(t)
	c.stdin = strings.NewReader("<p>Creator</p>")
	id := run("page", "create", "--html", "--reason", "Creator", "--layout", "column", "--title", "Creator", "--file", "-", "--no-open")["pageId"].(string)
	const agent = "10000000-0000-4000-8000-000000000777"
	if out := run("page", "creator", id, agent); out["changed"] != true {
		t.Fatal(out)
	}
	owner := object{"id": agent, "name": agent}
	if read := run("page", "read", id); fmt.Sprint(read["owner"]) != fmt.Sprint(owner) || read["meta"].(object)["creator"] != nil {
		t.Fatal(read["meta"])
	}
	if out := run("page", "set", id, "--owner", agent); out["changed"] != false {
		t.Fatal(out)
	}
}

// Rust page/patch.rs supplies the header, exact-placement and EOF cases.
func TestUnifiedDiffPlacement(t *testing.T) {
	for _, tc := range []struct{ source, diff, want string }{
		{"new\nalpha\nbeta\ngamma\ndelta\n", "--- a/page.html\n+++ b/page.html\n@@ -2,3 +2,3 @@ section\n beta\n-gamma\n+GAMMA\n delta\n", "new\nalpha\nbeta\nGAMMA\ndelta\n"},
		{"x\ndup\ny\nz\ndup\ny\n", "@@ -5,2 +5,2 @@\n-dup\n+DUP\n y\n", "x\ndup\ny\nz\nDUP\ny\n"},
		{"old", "@@ -1 +1 @@\n-old\n\\ No newline at end of file\n+new\n", "new\n"},
		{"a\r\nc\r\n", "@@ -1 +1 @@\n-a\r\n+b\r\n", "b\r\nc\r\n"},
		{"-- old\nctx\n", "@@ -1,2 +1,2 @@\n--- old\n+++ new\n ctx\n", "++ new\nctx\n"},
		{"a\nb\nc\n", "@@ -3 +2,0 @@\n-c\n@@ -1 +1,2 @@\n a\n+b\n", "a\nb\nb\n"},
		{"a\n\n", "@@ -1,2 +1,2 @@\n-a\n+A\n\n", "A\n\n"},
	} {
		h, err := parseDiff(tc.diff)
		if err != nil {
			t.Fatal(tc.diff, err)
		}
		if got, err := applyDiff(tc.source, h); err != nil || got != tc.want {
			t.Fatalf("%q: got %q, %v", tc.diff, got, err)
		}
	}
	for _, raw := range []string{"--- a\n+++ b\n", "@@ -1,3 +1,3 @@\n a\n", "@@ -1 +1 @@\n a\n b\n", "@@ -1 +1 @@\n?a\n", "@@ -3,0 +4 @@\n+x\n", "@@ -1 +1 @@\n\\ stray\n a\n", "@@ -18446744073709551616 +1 @@\n a\n"} {
		if _, err := parseDiff(raw); !errors.Is(err, errInputInvalid) {
			t.Fatalf("accepted %q: %v", raw, err)
		}
	}
	for _, tc := range []struct{ source, diff, why string }{
		{"a\na\na\n", "@@ -4,2 +4 @@\n-a\n a\n", "matches the page 2 times"},
		{"prefix old\n", "@@ -1 +1 @@\n-old\n+new\n", "Hunk 1 (old line 1)"},
		{"a\nb\nc\n", "@@ -1,2 +1,2 @@\n-a\n+A\n b\n@@ -2,2 +2,2 @@\n-b\n+B\n c\n", "Hunks 1 and 2 overlap"},
	} {
		h, err := parseDiff(tc.diff)
		if err != nil {
			t.Fatal(err)
		}
		if got, err := applyDiff(tc.source, h); got != "" || !errors.Is(err, errPatchConflict) || !strings.Contains(err.Error(), tc.why) {
			t.Fatal(got, err)
		}
	}
}

func TestUnifiedDiffPublication(t *testing.T) {
	c, run := testLocalCommand(t)
	const source = "<h1>Plan</h1>\n<p>Keep</p>\n<p>Old</p>"
	c.stdin = strings.NewReader(source)
	id := run("page", "create", "--html", "--layout", "column", "--reason", "Patch", "--title", "Plan", "--file", "-", "--no-open")["pageId"].(string)
	read := func() object { return run("page", "read", id) }
	before := read()["revision"].(string)
	patch := func(flags ...string) error {
		return c.local(t.Context(), append([]string{"page", "patch", id}, flags...))
	}
	const first = "@@ -1 +1 @@\n-<h1>Plan</h1>\n+<h1>Next</h1>\n"
	c.stdin = strings.NewReader(first + "@@ -3 +3 @@\n-stale\n+new\n")
	if err := patch("--diff", "-"); !errors.Is(err, errPatchConflict) || !strings.Contains(err.Error(), "Hunk 2") {
		t.Fatal(err)
	}
	c.stdin = strings.NewReader("@@ -1 +1 @@\n-<h1>Plan</h1>\n+<img src=\"colab-attachment:0123abcd\">\n")
	var refused *checkRefusal
	if err := patch("--diff", "-", "--strict"); !errors.As(err, &refused) {
		t.Fatal(err)
	}
	for _, flags := range [][]string{{"--diff", "-", "--find-file", "-", "--replace", "x"}, {"--diff", "-", "--file", "x"}, {"--diff", "-", "--diff", "y"}, {"--diff", "-", "--find", "a", "--replace", "b"}} {
		input := strings.NewReader(first)
		c.stdin = input
		if err := patch(flags...); !errors.Is(err, errInputInvalid) || input.Len() != len(first) {
			t.Fatal(flags, err)
		}
	}
	if now := read(); now["revision"] != before || now["source"] != source {
		t.Fatal(now)
	}
	file := filepath.Join(t.TempDir(), "change.diff")
	if err := os.WriteFile(file, []byte(first+"@@ -3 +3 @@\n-<p>Old</p>\n\\ No newline at end of file\n+<p>New</p>\n\\ No newline at end of file\n"), 0600); err != nil {
		t.Fatal(err)
	}
	result := run("page", "patch", id, "--diff="+file, "--expected-revision", before)
	now := read()
	if result["changed"] != true || now["revision"] != result["revision"] || now["revision"] == before || now["source"] != "<h1>Next</h1>\n<p>Keep</p>\n<p>New</p>" {
		t.Fatal(now, result)
	}
	c.stdin = strings.NewReader("@@ -2 +2 @@\n <p>Keep</p>\n")
	if noop := run("page", "patch", id, "--diff", "-"); noop["changed"] != false || noop["revision"] != now["revision"] {
		t.Fatal(noop)
	}
}

func TestPatchRetryRequiresConfirmedStaleBase(t *testing.T) {
	for _, tc := range []struct {
		guarded  bool
		err      error
		attempts int
	}{
		{false, serve.ErrStaleBase, 4}, {true, serve.ErrStaleBase, 1},
		{false, colabstore.ErrConflict, 1}, {false, serve.ErrUnavailable, 1}, {false, errPatchConflict, 1},
	} {
		seen := map[string]bool{}
		_, _, err := publishPatch(t.Context(), tc.guarded, func(op string) (*colabstore.Outcome, error) {
			if seen[op] {
				t.Fatal("reused rejected operation")
			}
			seen[op] = true
			return nil, tc.err
		})
		if err != tc.err || len(seen) != tc.attempts {
			t.Fatal(tc, err, seen)
		}
	}
}

func TestPatchReevaluatesAfterConcurrentPublication(t *testing.T) {
	for _, tc := range []struct {
		name, find, replace, want string
		guarded                   bool
		err                       error
	}{
		{"merge", "</p>", "</p><p>Peer</p>", "<p>Final</p><p>Peer</p>", false, nil},
		{"overlap", "Draft", "Peer", "<p>Peer</p>", false, errPatchConflict},
		{"fenced", "</p>", "</p><p>Peer</p>", "<p>Draft</p><p>Peer</p>", true, serve.ErrStaleBase},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, run := testLocalCommand(t)
			ctx := t.Context()
			c.stdin = strings.NewReader("<p>Draft</p>")
			id := run("page", "create", "--html", "--reason", "Review", "--layout", "column", "--file", "-", "--title", "Race", "--no-open")["pageId"].(string)
			s, err := serve.Bind(ctx, c.root, c.exe, nil)
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan error, 1)
			go func() { done <- s.Run(ctx, "attached") }()
			defer func() {
				s.Stop()
				if err := <-done; err != nil {
					t.Error(err)
				}
			}()
			attempts := 0
			op, out, err := publishPatch(ctx, tc.guarded, func(op string) (*colabstore.Outcome, error) {
				attempts++
				return serve.Publish(ctx, c.root, c.exe, id, func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
					next, err := replaceAnchors(v.Content["html"].(string), []string{"Draft"}, []string{"Final"})
					if err != nil {
						return nil, err
					}
					prepared, err := o.PrepareContent(ctx, v, w, op, colabdecoder.ContentEdit{Source: next})
					if err == nil && attempts == 1 {
						// A second CLI commits after this snapshot was signed, before
						// the socket receives it. No scheduler or timing assumptions.
						run("page", "patch", id, "--find", tc.find, "--replace", tc.replace)
					}
					return prepared, err
				})
			})
			wantAttempts := 2
			if tc.guarded {
				wantAttempts = 1
			}
			if !errors.Is(err, tc.err) || attempts != wantAttempts {
				t.Fatal(attempts, out, err)
			}
			got := run("page", "read", id)
			if got["source"] != tc.want {
				t.Fatal(got)
			}
			if err == nil && (out == nil || out.Key.OperationID != op || got["revision"] != out.Revision) {
				t.Fatal(op, out, got)
			}
		})
	}
}
