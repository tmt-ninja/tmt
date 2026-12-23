package colabcmd

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

func TestEditLocksAndAgentPatches(t *testing.T) {
	c, run := testLocalCommand(t)
	ctx := t.Context()
	const src = "<p>Draft</p>\n<p>Notes</p>\n"
	c.stdin = strings.NewReader(src)
	id := run("page", "create", "--html", "--reason", "Review", "--layout", "column", "--file", "-", "--title", "Locks", "--no-open")["pageId"].(string)
	read := func() object { return run("page", "read", id) }
	before := read()["revision"].(string)
	a, b := newID(), newID()
	c.core = filepath.Join(t.TempDir(), "core")
	as := func(who, presence string) {
		script := fmt.Sprintf(`#!/bin/sh
case "$*" in
"identity show --json") echo '{"identity":{"id":"%s","name":"Writer"}}';;
"ls --json") echo '{"identities":[{"id":"%s","presence":"%s"},{"id":"%s","presence":"active"}]}';;
*) exit 1;;
esac
`, who, a, presence, b)
		if err := os.WriteFile(c.core, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	as(a, "active")
	t.Setenv("TMT_AGENT", "Writer")
	lock := run("page", "lock", id[:8], "--find", "Draft")
	first := lock["locks"].([]any)[0].(object)
	lockID := first["lockId"].(string)
	if first["target"].(object)["prefix"] != "<p>" || lock["revision"] == before || lock["revision"] != read()["revision"] {
		t.Fatal(lock)
	}
	patch := func(find, repl string) error {
		return c.local(ctx, []string{"page", "patch", id, "--find", find, "--replace", repl})
	}
	if err := patch("missing", "New"); err == nil {
		t.Fatal("accepted missing anchor")
	}
	if read()["revision"] != lock["revision"] {
		t.Fatal("failed patch lost explicit lock")
	}
	as(b, "active")
	for _, args := range [][]string{{lockID[:8]}, {lockID, "--stale"}} {
		if err := c.pageLock(ctx, "unlock", id, args); !errors.Is(err, errLockHeld) {
			t.Fatal(err)
		} else if _, text := c.refusal(append([]string{"page", "unlock", id}, args...), err); !strings.Contains(text, "Another agent holds this lock, so it was not given up. Wait") {
			t.Fatal(text)
		}
	}
	if err := patch("Draft", "Done"); !errors.Is(err, errRegionLocked) {
		t.Fatalf("overlap: %v", err)
	}
	view := read()
	if view["source"] != src || len(view["editLocks"].([]any)) != 1 {
		t.Fatal(view)
	}
	if err := c.patch(ctx, id, []string{"--find", "Notes", "--replace", "Other", "--expected-revision", before}); !errors.Is(err, colabstore.ErrConflict) || read()["revision"] != view["revision"] {
		t.Fatal(err)
	}
	got := run("page", "patch", id, "--find", "Notes", "--replace", "Other", "--expected-revision", view["revision"].(string))
	if got["lockRelease"].(object)["confirmed"] != true || got["revision"] != read()["revision"] {
		t.Fatal(got)
	}
	as(a, "active")
	replacement := run("page", "lock", id, "--whole")
	if err := c.releasePatch(ctx, id, []string{lockID}, object{}, nil); err != nil || read()["revision"] != replacement["revision"] {
		t.Fatal("released replacement", err)
	}
	result := run("page", "patch", id, "--find", "Draft", "--replace", "Done")
	if view := read(); view["editLocks"] != nil || view["source"] != "<p>Done</p>\n<p>Other</p>\n" || view["revision"] != result["revision"] {
		t.Fatal(view, result)
	}
	run("page", "lock", id, "--whole")
	as(b, "unknown")
	if err := patch("Done", "Bad"); !errors.Is(err, errRegionLocked) {
		t.Fatal(err)
	}
	as(b, "broken")
	if err := c.pageLock(ctx, "unlock", id, []string{"--stale"}); err == nil || read()["editLocks"] == nil {
		t.Fatal("invalid observation cleared lock")
	}
	as(b, "offline")
	if read()["editLocks"] != nil || run("page", "unlock", id, "--stale")["changed"] != true || run("page", "unlock", id, "--stale")["changed"] != false {
		t.Fatal("stale unlock")
	}
	as(a, "active")
	run("page", "lock", id, "--whole")
	as(b, "active")
	t.Setenv("TMT_AGENT", "")
	if err := patch("Done", "Human"); err != nil || read()["editLocks"] == nil {
		t.Fatal(err)
	}
}
func TestLockRanges(t *testing.T) {
	target := object{"exact": "中", "prefix": "", "suffix": ""}
	for _, tc := range []struct {
		old, next string
		want      bool
	}{
		{"a中b", "a中b", false}, {"a中b", "aX中b", true}, {"a中b", "a中Xb", true}, {"a中b", "a丰b", true}, {"中中", "中", true}, {"a", "b", true}, {"a\n中\nb", "x\n中\ny", false},
	} {
		if got := overlapsLock(target, tc.old, colabschema.ChangedRanges(tc.old, tc.next)); got != tc.want {
			t.Errorf("%+v: %v", tc, got)
		}
	}
}
