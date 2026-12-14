package colabcmd

import (
	"bytes"
	"encoding/json"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"os"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "__decoder" {
		os.Exit(Run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr, nil))
	}
	os.Exit(clitest.RunGuarded(m, false))
}
func TestStructuredPageOfflineAndServing(t *testing.T) {
	root, err := os.MkdirTemp("/tmp", "cb-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(root)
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
	changed := run(`[{"op":"text","id":"`+block+`","replace":{"find":"Before","with":"After"}},{"op":"insert","type":"heading","text":"Next","props":{"level":2}}]`, "block", "batch", id, "--file", "-")
	if changed["revision"] == inserted["revision"] || len(changed["blockIds"].([]any)) != 1 {
		t.Fatal("missing publication")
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
	if len(run("", "block", "ls", id)["blocks"].([]any)) != 1 || len(run("", "block", "ls", id, "--all")["blocks"].([]any)) != 2 {
		t.Fatal("incorrect deleted block visibility")
	}
	second := run("", "page", "create", "--title", "Second", "--no-open")["pageId"].(string)
	if err := c.local(t.Context(), []string{"page", "set", second, "--team", "planning"}); err == nil || err.Error() != "COLAB_TEAM_TAKEN" {
		t.Fatal("duplicated team", err)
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
