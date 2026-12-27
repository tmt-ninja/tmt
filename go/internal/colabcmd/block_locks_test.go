package colabcmd

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageops"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

func TestAgentLocksBlocksBeforeChangingThem(t *testing.T) {
	c, run := testLocalCommand(t)
	refuse := func(want error, args ...string) string {
		t.Helper()
		err := c.local(t.Context(), args)
		if !errors.Is(err, want) {
			t.Fatalf("%v: %v, want %v", args, err, want)
		}
		return err.Error()
	}
	t.Setenv("TMT_AGENT", "")
	id := run("page", "create", "--title", "Locks", "--no-open")["pageId"].(string)
	block := make([]string, 20)
	for i := range block {
		block[i] = run("block", "insert", id, "--type", "paragraph", "--text", fmt.Sprint("Text ", i))["blockIds"].([]any)[0].(string)
	}
	a, b := newID(), newID()
	c.core = filepath.Join(t.TempDir(), "core")
	as := func(who string) {
		t.Helper()
		show := fmt.Sprintf(`echo '{"identity":{"id":"%s","name":"Writer"}}'`, who)
		if who == "" {
			show = `echo '{"error":{"code":"IDENTITY_REQUIRED"}}'; exit 1`
		}
		script := fmt.Sprintf(`#!/bin/sh
case "$*" in
"identity show --json") %s;;
"identity show --json -- Job") echo '{"identity":{"id":"%s","name":"Job"}}';;
"ls --json") echo '{"identities":[{"id":"%s","presence":"active"},{"id":"%s","presence":"active"}]}';;
*) exit 1;;
esac
`, show, b, a, b)
		if err := os.WriteFile(c.core, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	as(a)
	t.Setenv("TMT_AGENT", "1")

	message := refuse(errLockRequired, "block", "text", id, block[0], "--find", "Text", "--replace", "New")
	if want := "tmt colab block lock " + id + " " + block[0]; !strings.HasSuffix(message, want) {
		t.Fatalf("%q does not end with %q", message, want)
	}
	lock := run("block", "lock", id, block[0], block[1], block[3])
	if lock["blocks"] != 3.0 || lock["places"] != 2.0 || lock["holder"] != "Writer" {
		t.Fatal(lock)
	}
	// A lock on other blocks is not enough, and a refused change keeps it.
	refuse(errLockRequired, "block", "delete", id, block[5])
	done := run("block", "text", id, block[1], "--find", "Text", "--replace", "New")
	released := done["lockRelease"].(object)
	if released["confirmed"] != true || released["released"].([]any)[0] != lock["lockId"] {
		t.Fatal(done)
	}
	if done["revision"] != run("block", "ls", id)["revision"] {
		t.Fatal("the receipt's revision is not the page's")
	}
	refuse(errLockRequired, "block", "text", id, block[1], "--find", "New", "--replace", "Newer")

	// An insert needs the block it goes next to; with none named, the last one.
	if message := refuse(errLockRequired, "block", "insert", id, "--type", "divider"); !strings.HasSuffix(message, block[19]) {
		t.Fatal(message)
	}
	run("block", "lock", id, block[2])
	run("block", "insert", id, "--type", "divider", "--after", block[2])

	// Eight places, not eight blocks.
	run(append([]string{"block", "lock", id}, block[4:]...)...)
	refuse(colabstore.ErrCapacity, "block", "lock", id, block[0], block[2], block[4], block[6], block[8], block[10], block[12], block[14], block[16])

	// Another live agent's blocks are refused; a job without a pane names itself.
	as("")
	if message := refuse(errNoHolder, "block", "text", id, block[0], "--find", "Text", "--replace", "New"); !strings.Contains(message, "--as NAME") {
		t.Fatal(message)
	}
	if message := refuse(errRegionLocked, "block", "lock", id, block[7], "--as", "Job"); !strings.Contains(message, "Writer is changing these blocks. Wait for it to finish or change other blocks") {
		t.Fatal(message)
	}
	message = refuse(errLockRequired, "block", "delete", id, block[1], "--as", "Job")
	if want := "tmt colab block lock " + id + " " + block[1] + " --as 'Job'"; !strings.HasSuffix(message, want) {
		t.Fatalf("%q does not end with %q", message, want)
	}
	run("block", "lock", id, block[1], "--as", "Job")
	if run("block", "unlock", id, "--as", "Job")["changed"] != true {
		t.Fatal("a job cannot give up its lock")
	}
	refuse(errLockRequired, "block", "delete", id, block[1], "--as", "Job")
	run("block", "lock", id, block[0], "--as", "Job")
	run("block", "text", id, block[0], "--find", "Text", "--replace", "New", "--as", "Job")

	as(a)
	if run("block", "unlock", id)["changed"] != true {
		t.Fatal("unlock")
	}
	refuse(errInputInvalid, "page", "lock", id, "--whole")
	// A person needs no lock.
	t.Setenv("TMT_AGENT", "")
	run("block", "text", id, block[4], "--find", "Text", "--replace", "Mine")
}

func lockedFor(blocks object, ops []any) []string {
	_, needed, _ := pageops.Locked(nil, "", blocks, ops, nil)
	return needed
}

func TestLockCoversWhatIsInsideABlock(t *testing.T) {
	at := func(parent, pos, kind string) object { return object{"parent": parent, "pos": pos, "type": kind} }
	blocks := object{
		"card": at("root", "A", "card"), "in": at("card", "A", "paragraph"),
		"table": at("root", "B", "table"), "row": at("table", "A", "row"), "last": at("root", "C", "paragraph"),
	}
	for _, tc := range []struct {
		name string
		ops  []any
		want string
	}{
		{"table row", []any{object{"op": "table", "id": "table", "row": "row"}}, "table"},
		{"insert into a card", []any{object{"op": "insert", "id": "n", "parent": "card"}}, "card"},
		{"insert first", []any{object{"op": "insert", "id": "n", "after": nil}}, "card"},
		{"insert last", []any{object{"op": "insert", "id": "n"}}, "last"},
		{"after a new block", []any{object{"op": "insert", "id": "n", "after": "in"}, object{"op": "insert", "id": "m", "after": "n"}}, "in"},
		{"move", []any{object{"op": "move", "id": "in", "after": "last"}}, "in last"},
	} {
		if got := strings.Join(lockedFor(blocks, tc.ops), " "); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	page := object{
		"h": at("root", "A", "heading"), "one": at("root", "B", "paragraph"), "gone": at("root", "C", "paragraph"),
		"two": at("root", "D", "card"), "next": at("root", "E", "heading"),
	}
	page["gone"].(object)["deleted"] = json.Number("1")
	if got := strings.Join(lockedFor(page, []any{object{"op": "topic", "id": "h"}}), " "); got != "h one two" {
		t.Errorf("a topic takes blocks in without their locks: %q", got)
	}
	if len(lockedFor(object{}, []any{object{"op": "insert", "id": "n"}})) != 0 {
		t.Error("an empty page asks for a lock")
	}
	if !pageops.Covers(blocks, map[string]bool{"card": true}, "in") || pageops.Covers(blocks, map[string]bool{"in": true}, "card") {
		t.Error("a lock covers what is inside, not what is around")
	}
	if n := places(blocks, map[string]bool{"card": true, "in": true, "last": true}); n != 2 {
		t.Error("places:", n)
	}
}
