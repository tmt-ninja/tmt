package colabcmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
)

func TestThreadResolveAndReopenPublishOneStatusEach(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	c := command{root: t.TempDir(), exe: exe, core: "/nonexistent/tmt", out: &buf, json: true}
	run := func(args ...string) object {
		t.Helper()
		buf.Reset()
		c.stdin = strings.NewReader("<p>Hello</p>")
		if err := c.local(t.Context(), args); err != nil {
			t.Fatal(args, err)
		}
		var out object
		if err := json.Unmarshal(buf.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	id := run("page", "create", "--html", "--layout", "column", "--reason", "Review", "--title", "Threads", "--file", "-", "--no-open")["pageId"].(string)
	thread, chat := newID(), newID()
	// A local-device annotation thread and a Chat thread (its ID is its writer's).
	_, err = serve.Publish(t.Context(), c.root, c.exe, id, func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
		c := v.Conversations()
		record := func(threadID string, anchor any) page.Record {
			return page.Record{Root: "threads", Key: threadID + ":1", Value: page.Object{"version": 1, "kind": "thread", "spaceId": c.SpaceID, "pageId": c.PageID, "epoch": c.Epoch,
				"senderDevice": w.ID, "revision": "1", "deleted": false, "deviceName": "Owner", "at": "1", "threadId": threadID, "anchor": anchor, "resolved": false}}
		}
		chat = w.ID
		return o.PrepareOwn(t.Context(), v, w, newID(), []page.Record{record(thread, page.Object{"exact": "Hello", "prefix": "", "suffix": ""}), record(chat, nil)})
	})
	if err != nil {
		t.Fatal(err)
	}
	listing := func() page.Thread {
		t.Helper()
		threads := run("threads", id)["threads"].([]any)
		for _, row := range threads {
			raw, _ := json.Marshal(row)
			var th page.Thread
			json.Unmarshal(raw, &th)
			if th.Id == thread {
				return th
			}
		}
		t.Fatal("thread missing", threads)
		return page.Thread{}
	}
	for _, only := range []string{thread, chat} {
		rows := run("threads", id[:8], "--thread", only)["threads"].([]any)
		if len(rows) != 1 || rows[0].(object)["id"] != only {
			t.Fatal(rows)
		}
	}
	if err := c.local(t.Context(), []string{"threads", id, "--thread=" + newID()}); err == nil || err.Error() != "COLAB_STATE_MISSING" {
		t.Fatal(err)
	}
	if err := c.local(t.Context(), []string{"threads", id, "--thread", thread[:8]}); !errors.Is(err, errInputInvalid) {
		t.Fatal(err)
	}
	resolved := run("threads", "resolve", id[:8], thread)
	action, _ := resolved["action"].(object)
	if resolved["changed"] != true || resolved["operationId"] == nil || resolved["resolved"] != true || action["actor"] != "agent" || action["previous"] != nil {
		t.Fatal("resolve receipt", resolved)
	}
	if th := listing(); !th.Resolved || th.Status["actionId"] != action["actionId"] {
		t.Fatal("resolve did not win", th)
	}
	if again := run("threads", "resolve", id, thread); again["changed"] != false || again["operationId"] != nil || again["action"] != nil {
		t.Fatal("repeated resolve published", again)
	}
	reopened := run("threads", "reopen", id, thread)
	next, _ := reopened["action"].(object)
	previous, _ := next["previous"].(object)
	if reopened["changed"] != true || previous["id"] != action["actionId"] || listing().Resolved {
		t.Fatal("reopen did not follow the resolve", reopened)
	}
	buf.Reset()
	if err := c.local(t.Context(), []string{"threads", "resolve", id, newID()}); !errors.Is(err, page.ErrThreadNotFound) {
		t.Fatal("unknown thread", err)
	}
	if err := c.local(t.Context(), []string{"threads", "resolve", id, chat}); !errors.Is(err, page.ErrThreadInactive) {
		t.Fatal("Chat thread", err)
	}
}

func TestResourceUpdateRequiresVisibleKeyCurrentRevisionAndCaller(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	c := command{root: t.TempDir(), exe: exe, core: t.TempDir() + "/core", out: &buf, json: true, stdin: strings.NewReader("<p>Source</p>")}
	run := func(args ...string) object {
		t.Helper()
		buf.Reset()
		if err := c.local(t.Context(), args); err != nil {
			t.Fatal(args, err)
		}
		var result object
		if err := json.Unmarshal(buf.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	id := run("page", "create", "--html", "--layout", "column", "--reason", "Review", "--title", "Resources", "--file", "-", "--no-open")["pageId"].(string)
	_, err = serve.Publish(t.Context(), c.root, c.exe, id, func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
		view := v.Conversations()
		msg := newID()
		records := []page.Record{
			{Root: "threads", Key: w.ID + ":1", Value: page.Object{"version": 1, "kind": "thread", "spaceId": view.SpaceID, "pageId": id, "epoch": view.Epoch, "senderDevice": w.ID, "revision": "1", "deleted": false, "deviceName": "Owner", "at": "1", "threadId": w.ID, "anchor": nil, "resolved": false}},
			{Root: "messages", Key: msg + ":1", Value: page.Object{"version": 1, "kind": "comment", "spaceId": view.SpaceID, "pageId": id, "epoch": view.Epoch, "senderDevice": w.ID, "revision": "1", "deleted": false, "deviceName": "Owner", "at": "2", "messageId": msg, "thread": object{"writer": w.ID, "id": w.ID}, "body": "[Issue](https://github.com/example/project/issues/12)"}},
		}
		return o.PrepareOwn(t.Context(), v, w, newID(), records)
	})
	if err != nil {
		t.Fatal(err)
	}
	const remote = `#!/bin/sh
if [ "$*" = "remote status --machine --json" ]; then
 echo '{"running":true,"origin":"http://127.0.0.1:8888","path":"/r/abcdefghijklmnop","machineId":"55555555-5555-4555-8555-555555555555"}'
 exit 0
fi
`
	core := func(script string) {
		if err := os.WriteFile(c.core, []byte(remote+script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	core("exit 1")
	ls := func() object { return run("resource", "ls", id) }
	list := ls()
	rows := list["resources"].([]any)
	if len(rows) != 1 || rows[0].(object)["title"] != "Issue" {
		t.Fatal(list)
	}
	key := rows[0].(object)["key"].(string)
	update := []string{"resource", "update", id, key, "--status", "ci-running", "--title", "Agent", "--expected-revision", list["revision"].(string)}
	if err := c.local(t.Context(), update); err == nil {
		t.Fatal("missing identity accepted")
	}
	core(`[ "$*" = "identity show --json" ] && echo '{"identity":{"id":"55555555-5555-4555-8555-555555555555","name":"Dev"}}'`)
	if changed := run(update...); changed["changed"] != true {
		t.Fatal(changed)
	}
	if err := c.local(t.Context(), update); err == nil {
		t.Fatal("accepted stale revision")
	}
	row := ls()["resources"].([]any)[0].(object)
	if row["title"] != "Agent" || row["metadata"].(object)["status"].(object)["agent"].(object)["name"] != "Dev" {
		t.Fatal(row)
	}
	run("resource", "rename", id, key, "Owner")
	run("resource", "pin", id, key)
	run("resource", "remove", id, key)
	removed := ls()
	update[len(update)-1] = removed["revision"].(string)
	if err := c.local(t.Context(), update); err == nil || !strings.Contains(err.Error(), "Resource key is not in the current index") {
		t.Fatal(err)
	}
	if after := ls(); len(after["resources"].([]any)) != 0 || after["revision"] != removed["revision"] {
		t.Fatal(after)
	}
	run("resource", "restore", id, key)
	restored := ls()["resources"].([]any)[0].(object)
	if restored["title"] != "Owner" || restored["group"] != "pinned" || restored["metadata"].(object)["pinned"] != true || len(restored["metadata"].(object)) != 2 {
		t.Fatal(restored)
	}
	run("resource", "unpin", id, key)
	if row := ls()["resources"].([]any)[0].(object); row["group"] != "github" || row["key"] != key || row["title"] != "Owner" || len(row["metadata"].(object)) != 1 {
		t.Fatal(row)
	}
}

func TestSelectedThreadKeepsOnlyItsOwnAndRelatedBatchAsks(t *testing.T) {
	c := page.Conversations{
		Threads: []page.Thread{{Id: "other"}, {Id: "chosen", Comments: []page.Comment{{Writer: "A", Id: "one"}}}},
		Asks: []page.Ask{
			{Thread: "chosen", OperationID: "direct"},
			{Thread: "other", Writer: "A", MessageIDs: []string{"two", "one"}, OperationID: "batch"},
			{Thread: "other", Writer: "B", MessageIDs: []string{"one", "two"}},
			{Thread: "other", Writer: "A", MessageIDs: []string{"one"}},
		},
	}
	if !selectThread(&c, "chosen") || len(c.Asks) != 2 || c.Asks[0].OperationID != "direct" || c.Asks[1].OperationID != "batch" {
		t.Fatal(c)
	}
}
