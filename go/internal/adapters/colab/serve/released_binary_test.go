package serve

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"github.com/tmt-ninja/tmt/go/test/clitest"
	"github.com/tmt-ninja/tmt/go/test/colabpages"
)

// releasedBinary is the tmt-colab that users run today. A space goes back and
// forth between it and this build on every upgrade and rollback.
func releasedBinary(t *testing.T) string {
	t.Helper()
	program := os.Getenv("TMT_COLAB_RELEASED_BINARY")
	if program == "" {
		t.Skip("TMT_COLAB_RELEASED_BINARY names no released tmt-colab")
	}
	return program
}

// releasedEnvironment reaches nothing of the machine it runs on: its Core only
// names the data folder, so there is no door, member or other space.
func releasedEnvironment(t *testing.T, root string) []string {
	t.Helper()
	home, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	core := filepath.Join(home, "tmt")
	must(t, clitest.LinkScript(core, "#!/bin/sh\nread -r request\ncase $request in *'\"storage.root\"'*) printf '{\"dataRoot\":\"%s\"}' '"+root+"';; *) exit 1;; esac\n"))
	data, err := filepath.EvalSymlinks(root)
	must(t, err)
	return []string{"HOME=" + home, "TMT_HOME=" + data, "TMT_EXECUTABLE=" + core, "PATH=", "LANG=C"}
}

func released(t *testing.T, program, root string, args ...string) []byte {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), program, args...)
	cmd.Env = releasedEnvironment(t, root)
	cmd.Stderr = os.Stderr
	out, err := clitest.Output(cmd)
	must(t, err)
	return out
}

// releasedServe runs the released serve on root, without a browser door, until
// the returned function ends it.
func releasedServe(t *testing.T, program, root string) (*fixture, func()) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), program, "serve", "--foreground", "--json")
	cmd.Env = releasedEnvironment(t, root)
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	must(t, err)
	must(t, clitest.Start(cmd))
	ended := make(chan error, 1)
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		_ = cmd.Process.Signal(os.Interrupt)
		select {
		case err := <-ended:
			must(t, err)
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			t.Error("the released serve did not exit")
		}
	}
	line, err := bufio.NewReader(out).ReadBytes('\n')
	go func() { ended <- cmd.Wait() }()
	t.Cleanup(stop)
	must(t, err)
	var ready struct{ State, Socket string }
	must(t, json.Unmarshal(line, &ready))
	if ready.State != "mounted" || ready.Socket != filepath.Join(root, "colab", "door.sock") {
		t.Fatalf("%s", line)
	}
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", ready.Socket)
	}}
	t.Cleanup(tr.CloseIdleConnections)
	return &fixture{root: root, client: &http.Client{Transport: tr}}, stop
}

// A browser that was away while its updates were combined, and the serve
// replaced by the previous release, gets the answers this build gives it.
func TestTheReleasedBuildAnswersForCoveredUpdates(t *testing.T) {
	program := releasedBinary(t)
	f := start(t)
	f.create(t)
	f.register(t, 4)
	space := f.Space()
	snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, id(1))
	must(t, err)
	var updates []object
	var previous [32]byte
	update := func(body []byte, seq int, after [32]byte) (object, [32]byte) {
		obj, err := colabmodel.SealObject(colabmodel.ObjectContext{Space: space, Page: id(1), Epoch: "1", Kind: "update", Namespace: "own", AuthorDevice: id(4), MembershipRevision: number(snap.Authority.Head.Revision), StreamSeq: fmt.Sprint(seq), PrevHash: after}, snap.Secret, [32]byte{4}, body)
		must(t, err)
		hash, err := obj.Hash()
		must(t, err)
		return object{"streamId": id(4), "seq": fmt.Sprint(seq), "envelopeHash": encode(hash[:]), "envelope": encode(obj.Bytes())}, hash
	}
	for seq := 1; seq <= 8; seq++ {
		var fields object
		fields, previous = update([]byte{0, 0}, seq, previous)
		updates = append(updates, fields)
	}
	// Another content at a place that is taken.
	conflict, _ := update([]byte{0, 0}, 2, [32]byte{})

	tab := f.dial(t, 4)
	for _, u := range updates[:5] {
		f.send(t, tab, "append", u)
		receive(t, tab, "receipt")
	}
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	merged, err := f.owner.Compact(t.Context(), v, f.local, id(4))
	must(t, err)
	if payload, err := f.owner.Store.Payload(t.Context(), colabstore.Stream{Page: id(1), ID: id(4), Epoch: 1}, 2); merged == 0 || err != nil || payload != nil {
		t.Fatalf("the updates are not covered: merged %d, %d bytes, %v", merged, len(payload), err)
	}
	tab.CloseNow()
	f.halt(t)

	answers := func(t *testing.T, f *fixture) (got []string) {
		send := func(c *websocket.Conn, kind string, fields object) {
			fields["version"], fields["space"], fields["page"], fields["epoch"], fields["type"] = 1, space, id(1), "1", kind
			must(t, c.Write(t.Context(), websocket.MessageText, wire(t, fields)))
		}
		answer := func(name string, c *websocket.Conn) (out object) {
			ctx, cancel := context.WithTimeout(t.Context(), receiveWait)
			defer cancel()
			_, raw, err := c.Read(ctx)
			must(t, err)
			must(t, json.Unmarshal(raw, &out))
			if name != "" {
				code, _ := out["code"].(string)
				got = append(got, strings.TrimSpace(fmt.Sprintf("%s: %v %s", name, out["type"], code)))
			}
			return out
		}
		at := func(n int) object {
			return object{"cursors": []any{object{"namespace": "own", "streamId": id(4), "seq": updates[n-1]["seq"], "envelopeHash": updates[n-1]["envelopeHash"]}}}
		}
		c := f.dial(t, 4)
		send(c, "hello", object{"device": id(4), "membershipRevision": "0", "cursors": []any{}})
		for more := true; more; {
			out := answer("", c)
			if out["type"] != "catchup" {
				t.Fatalf("%v", out)
			}
			more = out["more"] == true
			send(c, "ack", at(2)) // gets an answer only when it is refused
		}
		send(c, "savestatus", object{"operationId": id(99)})
		answer("acknowledged a covered update", c)
		send(c, "append", updates[1])
		answer("the same update again", c)
		send(c, "append", updates[5])
		answer("a new update", c)
		behind := f.dial(t, 4)
		send(behind, "subscribe", at(2))
		answer("resumed from a covered update", behind)
		last := f.dial(t, 4)
		send(last, "append", conflict)
		answer("another update at a covered place", last)
		send(last, "append", updates[6])
		answer("after the conflict", last)
		return got
	}
	copied, err := os.MkdirTemp("/tmp", "cs-")
	must(t, err)
	t.Cleanup(func() { must(t, colabpages.RemoveAll(copied)) })
	copyRoot(t, f.root, copied)
	old, stop := releasedServe(t, program, f.root)
	fromRelease := answers(t, old)
	stop()
	exe, err := os.Executable()
	must(t, err)
	fromThis := answers(t, serveAt(t, copied, exe, ""))
	want := []string{
		"acknowledged a covered update: saveresult", "the same update again: receipt", "a new update: receipt",
		"resumed from a covered update: error RESYNC_REQUIRED", "another update at a covered place: error CONFLICT", "after the conflict: error CONFLICT",
	}
	if !slices.Equal(fromRelease, want) || !slices.Equal(fromThis, want) {
		t.Errorf("the released build\n %q\nthis build\n %q\nwant\n %q", fromRelease, fromThis, want)
	}
}

func TestTheReleasedBuildReadsAndEditsCollectedSharedContent(t *testing.T) {
	program := releasedBinary(t)
	f, _ := sharedBoardWithDeletion(t)
	compactSharedBoard(t, f)
	f.halt(t)
	var listed struct{ Blocks []object }
	must(t, json.Unmarshal(released(t, program, f.root, "block", "ls", id(1), "--all", "--json"), &listed))
	if len(listed.Blocks) != 1 || listed.Blocks[0]["id"] != id(50) || listed.Blocks[0]["text"].(object)["s"] != "kept" {
		t.Fatal("release did not read the collected page", listed)
	}
	released(t, program, f.root, "block", "insert", id(1), "--type", "paragraph", "--text", "from the release", "--json")
	exe, err := os.Executable()
	must(t, err)
	next := serveAt(t, f.root, exe, "")
	v, err := next.owner.Read(t.Context(), id(1))
	must(t, err)
	blocks := v.Content["blocks"].(object)
	if len(blocks) != 2 || blocks[id(50)] == nil || blocks[id(51)] != nil {
		t.Fatal("release edit did not survive restart", blocks)
	}
	for key, block := range blocks {
		want := "from the release"
		if key == id(50) {
			want = "kept"
		}
		if block.(object)["text"].(object)["s"] != want {
			t.Fatal("unexpected text after restart", key)
		}
	}
}

// The counters stay right while the released build, which does not know them,
// writes to a page and combines it.
func TestTheReleasedBuildKeepsTheCountersRight(t *testing.T) {
	program := releasedBinary(t)
	f := start(t)
	f.manage(t, "page.create", object{"pageId": id(1), "title": "Counted", "pageType": "blocks", "source": ""})
	f.halt(t)
	for n := range 4 {
		released(t, program, f.root, "block", "insert", id(1), "--type", "paragraph", "--text", fmt.Sprint("from the release ", n), "--json")
	}
	checkCounters(t, f.root, 4)
	released(t, program, f.root, "page", "compact", id(1), "--json")
	checkCounters(t, f.root, 4)
	exe, err := os.Executable()
	must(t, err)
	next := serveAt(t, f.root, exe, "")
	v, err := next.owner.Read(t.Context(), id(1))
	must(t, err)
	if blocks := v.Content["blocks"].(object); len(blocks) < 4 {
		t.Errorf("%d blocks after the release wrote four", len(blocks))
	}
	edit, err := structuredEdit(frame{Type: "blocks", Ops: wire(t, []any{object{"op": "insert", "type": "paragraph", "id": id(700), "text": "from this build"}})})
	must(t, err)
	attribute(edit.Structured, next.local.ID)
	edit.Receipt = &colabschema.BlockReceipt{}
	p, err := next.owner.PrepareContent(t.Context(), v, next.local, id(701), edit)
	must(t, err)
	_, _, err = next.owner.Commit(t.Context(), p)
	must(t, err)
	checkCounters(t, f.root, 5)
}

func checkCounters(t *testing.T, root string, atLeast int) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(root, "colab", "space.db")+"?mode=ro&_pragma=busy_timeout(5000)")
	must(t, err)
	defer db.Close()
	var counted, receipts, counters, bytes int64
	must(t, db.QueryRowContext(t.Context(), `SELECT (SELECT count(*) FROM receipts WHERE page=?1), receipts,
		(SELECT coalesce(sum(length(payload)),0) FROM receipts WHERE page=?1), receipt_bytes FROM page_usage WHERE page=?1`, id(1)).Scan(&counted, &receipts, &bytes, &counters))
	if counted != receipts || bytes != counters || counted < int64(atLeast) {
		t.Errorf("%d updates of %d bytes, counted as %d of %d", counted, bytes, receipts, counters)
	}
}

// halt ends the fixture's serve and waits for it.
func (f *fixture) halt(t *testing.T) {
	t.Helper()
	f.Stop()
	select {
	case err := <-f.done:
		must(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("serve did not exit")
	}
}

// writesBack tells whether a build can write back text that only this build's
// page store has: one of its own has the same tables.
func writesBack(t *testing.T, program string) bool {
	t.Helper()
	root, err := os.MkdirTemp("/tmp", "cs-")
	must(t, err)
	t.Cleanup(func() { must(t, colabpages.RemoveAll(root)) })
	_, stop := releasedServe(t, program, root) // it makes the space
	stop()
	cmd := exec.CommandContext(t.Context(), program, "settings", "page-store", "on", "--json")
	cmd.Env = releasedEnvironment(t, root)
	if _, err = clitest.CombinedOutput(cmd); err != nil {
		return false // it cannot be turned on there
	}
	_, stop = releasedServe(t, program, root)
	stop()
	own := t.TempDir()
	for _, name := range []string{"colab", "keys"} {
		must(t, os.Mkdir(filepath.Join(own, name), 0o700))
	}
	store, err := pagestore.Open(t.Context(), own, "space", pagestore.KeyFile{Path: filepath.Join(own, "keys", "own.key")})
	must(t, err)
	must(t, store.Close())
	return tablesOf(t, root) == tablesOf(t, own)
}

// tablesOf is the version of a page store, from the head of its file.
func tablesOf(t *testing.T, root string) uint32 {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "colab", pagestore.DatabaseName))
	must(t, err)
	if version := binary.BigEndian.Uint32(raw[60:]); version > 0 {
		return version
	}
	t.Fatal("the page store has no version yet")
	return 0
}

// A space goes back to the released build after a normal stop. After a crash
// the serve of a release with the same page store writes the newest text back
// itself. Any other refuses the space until a newer build has done that.
func TestTheReleasedBuildNeverShowsOlderText(t *testing.T) {
	program := releasedBinary(t)
	f := typedFixture(t)
	tab := f.openTab(t, f.dial(t, 4), id(4))
	tab.join(colabmodel.NewGeneratedID(), true)
	tab.send(typing("Typed. "))
	tab.changed()
	list := func(root string) (string, error) {
		cmd := exec.CommandContext(t.Context(), program, "block", "ls", id(1), "--json")
		cmd.Env = releasedEnvironment(t, root)
		out, err := clitest.CombinedOutput(cmd)
		return string(out), err
	}
	crashed := f.crashed(t)
	out, err := list(crashed)
	if writesBack(t, program) {
		// alpha.695 cannot end the write-ahead log of space.db while its command
		// reads the file. The command then says that the file is in use.
		if err == nil != strings.Contains(out, "Typed. Start.") || err != nil && !strings.Contains(out, "database is locked") {
			t.Fatal(out, err)
		}
		_, stop := releasedServe(t, program, crashed)
		stop()
		if out, err = list(crashed); err != nil || !strings.Contains(out, "Typed. Start.") {
			t.Fatal(out, err)
		}
	} else if err == nil || !strings.Contains(out, "saved by a newer Colab") && !strings.Contains(out, "database is locked") || strings.Contains(out, "Start.") {
		t.Fatal(out, err)
	}
	exe, err := os.Executable()
	must(t, err)
	s, err := openOwner(t.Context(), crashed, exe, false)
	must(t, err)
	must(t, s.release())
	if out, err := list(crashed); err != nil || !strings.Contains(out, "Typed. Start.") {
		t.Fatal(out, err)
	}
	f.halt(t)
	if out, err := list(f.root); err != nil || !strings.Contains(out, "Typed. Start.") {
		t.Fatal(out, err)
	}
}

// The released build has no write-ahead log for space.db. It opens the file
// while that log is in use, and after a crash it takes over what the log has.
func TestTheReleasedBuildTakesOverTheLog(t *testing.T) {
	program := releasedBinary(t)
	f := typedFixture(t)
	crashed := f.crashed(t)
	if info, err := os.Stat(filepath.Join(crashed, "colab", "space.db-wal")); err != nil || info.Size() == 0 {
		t.Fatal("the page is not only in the log", err)
	}
	insert := func(root string) {
		t.Helper()
		released(t, program, root, "block", "insert", id(1), "--type", "paragraph", "--text", "from the release", "--json")
	}
	insert(crashed)
	f.halt(t)
	insert(f.root)
	for _, root := range []string{crashed, f.root} {
		if files, err := filepath.Glob(filepath.Join(root, "colab", "space.db*")); err != nil || len(files) != 1 {
			t.Error(files, err)
		}
		exe, err := os.Executable()
		must(t, err)
		next := serveAt(t, root, exe, "")
		v, err := next.owner.Read(t.Context(), id(1))
		must(t, err)
		if blocks := v.Content["blocks"].(object); len(blocks) != 2 {
			t.Errorf("%d blocks after the release added one to one", len(blocks))
		}
		next.halt(t)
	}
}

// The rehearsal of going back (#8101): with the page store on, two people and
// a command edit a new page, Colab is killed, the released build takes over,
// repeats an operation and edits, and this build comes back. Every block,
// comment and receipt is the same on each side.
func TestGoingBackToTheReleasedBuildAndForward(t *testing.T) {
	program := releasedBinary(t)
	was := pageowner.ForTests
	pageowner.ForTests = nil
	t.Cleanup(func() { pageowner.ForTests = was })
	exe, err := os.Executable()
	must(t, err)
	root, err := os.MkdirTemp("/tmp", "cs-")
	must(t, err)
	t.Cleanup(func() { must(t, colabpages.RemoveAll(root)) })
	s, err := openOwner(t.Context(), root, exe, false)
	must(t, err)
	must(t, s.release())
	_, err = PreparePageStore(root)
	must(t, err)
	must(t, os.WriteFile(filepath.Join(root, "colab", "settings.json"), fmt.Appendf(nil, `{"pageStore":%d}`, time.Now().UnixMilli()), 0o600))

	edit := func(root, operation string, op object) *colabstore.Outcome {
		t.Helper()
		out, err := Edit(t.Context(), root, exe, id(1), operation, func(*page.View) (colabdecoder.ContentEdit, error) {
			return colabdecoder.ContentEdit{Structured: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{op}}}}, nil
		})
		must(t, err)
		return out
	}
	// seen is what a command reads: each block's text, and what each comment is on.
	seen := func(root string) map[string]string {
		t.Helper()
		out := map[string]string{}
		must(t, ReadLocal(t.Context(), root, exe, func(o *page.Owner) error {
			v, err := o.Read(t.Context(), id(1))
			if err != nil {
				return err
			}
			for id, b := range v.Content["blocks"].(object) {
				if b.(object)["deleted"] == nil {
					out[id] = b.(object)["text"].(object)["s"].(string)
				}
			}
			for _, th := range v.Conversations().Threads {
				out["comment "+th.Id] = string(wire(t, th.Anchor))
			}
			return nil
		}))
		return out
	}

	f := serveAt(t, root, exe, "")
	f.register(t, 4)
	f.register(t, 5)
	must(t, f.owner.Create(t.Context(), id(1), f.local, object{"html": "", "meta": object{"title": "Typed", "pageType": "blocks"}, "blocks": object{}}))
	edit(root, id(901), object{"op": "insert", "id": id(typedBlock), "type": "paragraph", "text": "Start."})
	_, err = Publish(t.Context(), root, exe, id(1), func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
		c := v.Conversations()
		return o.PrepareOwn(t.Context(), v, w, id(902), []page.Record{{Root: "threads", Key: id(70) + ":1", Value: object{"version": 1, "kind": "thread", "spaceId": c.SpaceID, "pageId": c.PageID, "epoch": c.Epoch,
			"senderDevice": w.ID, "revision": "1", "deleted": false, "deviceName": "Owner", "at": "1", "threadId": id(70), "anchor": object{"block": id(typedBlock)}, "resolved": false}}})
	})
	must(t, err)
	var tabs []*openTab
	for _, device := range []int{4, 5} {
		tab := f.openTab(t, f.dial(t, device), id(device))
		if joined := tab.join(colabmodel.NewGeneratedID(), true); !joined.Stored {
			t.Fatal("the new page is not in the page store")
		}
		tabs = append(tabs, tab)
	}
	type typed struct {
		tab  int
		text string
	}
	for _, by := range []typed{{0, "One. "}, {1, "Two. "}} {
		tabs[by.tab].send(typing(by.text))
		for _, tab := range tabs {
			tab.changed()
		}
	}
	// A command that got no answer sends the same signed edit again.
	var signed *page.Publication
	command := func(root string) *colabstore.Outcome {
		t.Helper()
		out, err := Publish(t.Context(), root, exe, id(1), func(o *page.Owner, v *page.View, w page.Writer) (_ *page.Publication, err error) {
			if signed == nil {
				edit := colabdecoder.ContentEdit{Structured: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{object{"op": "insert", "id": id(60), "type": "paragraph", "text": "From a command."}}}}}
				attribute(edit.Structured, w.ID)
				signed, err = o.PrepareContent(t.Context(), v, w, id(903), edit)
			}
			return signed, err
		})
		must(t, err)
		return out
	}
	first := command(root)
	for _, tab := range tabs {
		tab.changed()
	}
	tabs[0].send(typing("Three. "))
	tabs[0].changed()
	crashed := f.crashed(t)
	before := seen(root)
	if len(before) != 3 || !strings.Contains(before[id(typedBlock)], "Three. ") || !strings.Contains(before[id(typedBlock)], "Two. ") {
		t.Fatal(before)
	}
	same := func(root string, want map[string]string) {
		t.Helper()
		if got := seen(root); !maps.Equal(got, want) {
			t.Fatalf("the page is\n %q\nand not\n %q", got, want)
		}
	}

	if !writesBack(t, program) {
		s, err := openOwner(t.Context(), crashed, exe, false)
		must(t, err)
		must(t, s.release())
	}
	_, stop := releasedServe(t, program, crashed)
	same(crashed, before)
	if again := command(crashed); !reflect.DeepEqual(again, first) {
		t.Fatalf("the operation was answered %+v, and now %+v", first, again)
	}
	same(crashed, before)
	raw := released(t, program, crashed, "block", "insert", id(1), "--type", "paragraph", "--text", "From the release.", "--json")
	edit(crashed, id(904), object{"op": "delete", "id": id(60)})
	after := seen(crashed)
	if len(after) != 3 || after[id(60)] != "" || after[id(typedBlock)] != before[id(typedBlock)] || after["comment "+id(70)] != before["comment "+id(70)] {
		t.Fatal(after, string(raw))
	}
	stop()

	next := serveAt(t, crashed, exe, "")
	same(crashed, after)
	tab := next.openTab(t, next.dial(t, 4), id(4))
	joined := tab.join(colabmodel.NewGeneratedID(), true)
	if !joined.Stored || textOf(joined.Page) != after[id(typedBlock)] {
		t.Fatalf("%+v", joined)
	}
	tab.send(typing("Back. "))
	tab.changed()
	after[id(typedBlock)] = "Back. " + after[id(typedBlock)]
	same(crashed, after)
	next.switched.compare.Store(true)
	next.compareDue(t.Context())
	if state := ReadPageStoreState(crashed); state.Stopped != nil || state.Problem != "" {
		t.Fatalf("%+v %+v", state, state.Stopped)
	}
	next.halt(t)
	// And once more after a normal stop.
	_, stop = releasedServe(t, program, crashed)
	same(crashed, after)
	stop()
}

// A hub's own folder is not for a Colab that knows no guests (#8764): it would
// serve the pages without their grants. It refuses and changes nothing.
func TestAReleaseWithoutGuestsLeavesAHubsFolderAlone(t *testing.T) {
	program := releasedBinary(t)
	command := func(root string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(t.Context(), program, args...)
		cmd.Env = releasedEnvironment(t, root)
		return clitest.CombinedOutput(cmd)
	}
	if out, err := command(t.TempDir(), "serve", "--foreground", "--json", "--hub"); err == nil || strings.Contains(string(out), "cannot serve a hub yet") {
		t.Skip("the released build knows guests")
	}
	f := hubFixture(t)
	f.halt(t)
	folder := func() map[string]string {
		files := map[string]string{}
		must(t, filepath.WalkDir(f.root, func(path string, entry os.DirEntry, err error) error {
			if err != nil || !entry.Type().IsRegular() {
				return err
			}
			body, err := os.ReadFile(path)
			files[path] = string(body)
			return err
		}))
		return files
	}
	before := folder()
	for _, args := range [][]string{{"serve", "--foreground", "--json"}, {"ls", "--json"}, {"settings", "page-store", "off", "--json"}, {"backup", "create", filepath.Join(t.TempDir(), "copy"), "--json"}} {
		out, err := command(f.root, args...)
		if err == nil {
			t.Errorf("%v succeeded: %s", args, out)
		}
		if args[0] == "serve" && !strings.Contains(string(out), "newer") {
			t.Errorf("the refusal does not say why: %s", out)
		}
	}
	after := folder()
	for path := range maps.Keys(after) {
		if before[path] != after[path] {
			t.Errorf("%s changed", path)
		}
	}
	for path := range maps.Keys(before) {
		if _, kept := after[path]; !kept {
			t.Errorf("%s is gone", path)
		}
	}
	// This build still has everything.
	next := serveAt(t, f.root, f.exe, "")
	must(t, next.allowGuests(t.Context()))
}
