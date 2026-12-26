//go:build colabshare

package serve

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

func (f *fixture) topic(t *testing.T, operation string, check bool, want int) (TopicMoved, string) {
	t.Helper()
	ask := TopicAsk{Version: 1, Operation: operation, Page: id(1), Topic: id(71), Check: check}
	if operation == "archive" {
		ask.By = "Ada"
	}
	code, raw, err := Post(t.Context(), f.root, TopicsPath, wire(t, ask))
	must(t, err)
	if code != want {
		t.Fatal(code, string(raw))
	}
	var out TopicMoved
	if code == 200 {
		must(t, json.Unmarshal(raw, &out))
	}
	return out, string(raw)
}

func (f *fixture) contentOf(t *testing.T, id string) object {
	t.Helper()
	v, err := f.owner.Read(t.Context(), id)
	must(t, err)
	return v.Content
}

// commentOn starts a thread on a block, with one comment and one that is deleted.
func (f *fixture) commentOn(t *testing.T, block string, thread int) {
	t.Helper()
	w := f.local
	record := func(root, key string, fields object) page.Record {
		value := object{"version": 1, "spaceId": f.Space(), "pageId": id(1), "epoch": "1", "senderDevice": w.ID, "revision": "1", "deleted": false, "deviceName": "Laptop", "at": "1000"}
		for k, v := range fields {
			value[k] = v
		}
		var out object
		must(t, json.Unmarshal(wire(t, value), &out))
		return page.Record{Root: root, Key: key + ":1", Value: out}
	}
	of := object{"writer": w.ID, "id": id(thread)}
	f.commitPage(t, func(v *page.View) (*page.Publication, error) {
		return f.owner.PrepareOwn(t.Context(), v, w, colabmodel.NewGeneratedID(), []page.Record{
			record("threads", id(thread), object{"kind": "thread", "threadId": id(thread), "anchor": object{"block": block}, "resolved": false}),
			record("messages", id(thread+1), object{"kind": "comment", "messageId": id(thread + 1), "thread": of, "body": "Is it ready?"}),
			record("messages", id(thread+2), object{"kind": "comment", "messageId": id(thread + 2), "thread": of, "body": "", "deleted": true}),
		})
	})
}

func (f *fixture) launch(t *testing.T) {
	t.Helper()
	f.command(t, object{"op": "insert", "id": id(71), "type": "topic", "text": "Launch"})
	f.command(t, object{"op": "insert", "id": id(72), "type": "card", "parent": id(71)})
	f.command(t, object{"op": "insert", "id": id(73), "type": "paragraph", "parent": id(72), "text": "Two levels down."})
	f.command(t, object{"op": "insert", "id": id(74), "type": "question", "parent": id(71), "text": "Ship?", "props": object{"description": "Why"}})
}

func TestATopicIsArchivedAndBroughtBackWithItsFilesAndComments(t *testing.T) {
	f, attach := withFiles(t)
	f.launch(t)
	data := bytes.Repeat([]byte("plan "), 1000)
	file := attach("plan.txt", data)
	f.command(t, object{"op": "insert", "id": id(75), "type": "image", "parent": id(71), "props": fileProps(file)})
	f.commentOn(t, id(73), 80)
	before := f.blocks(t)

	would, _ := f.topic(t, "archive", true, 200)
	if !would.Changed || would.Blocks != 4 || would.Files != 1 || would.Threads != 1 || would.Questions != 1 || f.blocks(t)[id(71)].(object)["props"].(object)["archived"] != nil {
		t.Fatal(would)
	}
	f.topic(t, "archive", false, 200)
	line := f.blocks(t)[id(71)].(object)["props"].(object)
	if line["archived"].(object)["by"] != "Ada" || f.blocks(t)[id(72)].(object)["deleted"] == nil {
		t.Fatal(f.blocks(t))
	}
	own := f.contentOf(t, id(71))
	meta := own["meta"].(object)
	if meta["title"] != "Launch" || meta["topicOf"].(object)["page"] != id(1) || meta["topicOf"].(object)["code"] != line["code"] || len(own["blocks"].(object)) != 4 || len(meta["attachments"].([]any)) != 2 {
		t.Fatal(own)
	}
	got, err := f.Server.fileOf(t.Context(), id(71), file)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatal(err)
	}
	record, err := f.Server.fileOf(t.Context(), id(71), colabschema.TopicRecordOf(own))
	if err != nil || !strings.Contains(string(record), "Is it ready?") {
		t.Fatal(string(record), err)
	}
	// Again changes nothing.
	if again, _ := f.topic(t, "archive", false, 200); again.Changed {
		t.Fatal(again)
	}

	back, _ := f.topic(t, "unarchive", false, 200)
	if back.Page != id(1) || back.Record || back.Apart || !back.Changed {
		t.Fatal(back)
	}
	after := f.blocks(t)
	for n := 71; n <= 75; n++ {
		was, is := before[id(n)].(object), after[id(n)].(object)
		if is["deleted"] != nil || is["parent"] != was["parent"] || is["pos"] != was["pos"] || text(is) != text(was) {
			t.Fatal(n, string(wire(t, was)), string(wire(t, is)))
		}
	}
	if got, err = f.Server.fileOf(t.Context(), id(1), file); err != nil || !bytes.Equal(got, data) {
		t.Fatal(err)
	}
	own = f.contentOf(t, id(71))
	if meta = own["meta"].(object); len(own["blocks"].(object)) != 0 || meta["attachments"] != nil || meta["topicOf"] == nil {
		t.Fatal(own)
	}
	if again, _ := f.topic(t, "unarchive", false, 200); again.Changed {
		t.Fatal(again)
	}
	// And once more, with another text.
	f.command(t, object{"op": "text", "id": id(73), "replace": object{"find": "Two levels down.", "with": "Changed since."}})
	f.topic(t, "archive", false, 200)
	f.topic(t, "unarchive", false, 200)
	if got := text(f.blocks(t)[id(73)]); got != "Changed since." {
		t.Fatal(got)
	}
	if got, err = f.Server.fileOf(t.Context(), id(1), file); err != nil || !bytes.Equal(got, data) {
		t.Fatal(err)
	}
}

func TestThePageOfAnArchivedTopicIsNotListedAndTakesNoChange(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	f.topic(t, "archive", false, 200)
	list, err := f.Server.listed(t.Context())
	must(t, err)
	if len(list.Pages) != 1 || list.Pages[0].ID != id(1) || len(list.PageIDs) != 1 {
		t.Fatal(string(wire(t, list)))
	}
	exe, err := os.Executable()
	must(t, err)
	_, err = Edit(t.Context(), f.root, exe, id(71), colabmodel.NewGeneratedID(), func(*page.View) (colabdecoder.ContentEdit, error) {
		return colabdecoder.ContentEdit{Structured: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": []any{object{"op": "delete", "id": id(73)}}}}}, nil
	})
	if !errors.Is(err, pageowner.ErrTopic) {
		t.Fatal(err)
	}
	v, err := f.owner.Read(t.Context(), id(71))
	must(t, err)
	if _, err = f.owner.PrepareOwn(t.Context(), v, f.local, id(90), []page.Record{{Root: "threads", Key: id(91) + ":1", Value: object{"kind": "thread"}}}); !errors.Is(err, pageowner.ErrTopic) {
		t.Fatal(err)
	}
	if _, err = f.applySharing(t.Context(), "share.start", id(71), []byte(`{}`)); err == nil {
		t.Fatal("the page of a topic was shared")
	}
	if err = f.takesFiles(t.Context(), id(71)); !errors.Is(err, pageowner.ErrTopic) {
		t.Fatal(err)
	}
	if text(f.contentOf(t, id(71))["blocks"].(object)[id(73)]) != "Two levels down." {
		t.Fatal("it changed")
	}
}

func TestATopicStaysWhileItsPageIsShared(t *testing.T) {
	f, _ := sharingFixture(t)
	f.launch(t)
	f.guestAction(t, 100, "share.start", object{"workspace": "home"}, 200)
	if _, raw := f.topic(t, "archive", false, 409); !strings.Contains(raw, `"COLAB_SHARED"`) {
		t.Fatal(raw)
	}
	f.guestAction(t, 101, "share.stop", object{}, 200)
	f.topic(t, "archive", false, 200)
	f.guestAction(t, 102, "share.start", object{"workspace": "home"}, 200)
	if _, raw := f.topic(t, "unarchive", false, 409); !strings.Contains(raw, `"COLAB_SHARED"`) {
		t.Fatal(raw)
	}
}

func TestATopicStaysWhileAnAgentIsAtWorkInIt(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	taken, err := LockBlocks(t.Context(), f.root, CommandLock{Page: id(1), Holder: id(9), Name: "Robin", Blocks: []string{id(73)}})
	if err != nil || taken == nil {
		t.Fatal(taken, err)
	}
	if _, raw := f.topic(t, "archive", false, 409); !strings.Contains(raw, `"COLAB_TOPIC_LOCKED"`) {
		t.Fatal(raw)
	}
}

// A serve that ended before the text moved left the topic open and an empty
// page. The next try ends what it began.
func TestAnArchiveThatWasCutOffIsDoneAgain(t *testing.T) {
	f, attach := withFiles(t)
	f.launch(t)
	data := []byte("the plan")
	file := attach("plan.txt", data)
	f.command(t, object{"op": "insert", "id": id(75), "type": "image", "parent": id(71), "props": fileProps(file)})
	f.commentOn(t, id(73), 80)
	ask := TopicAsk{Version: 1, Operation: "archive", Page: id(1), Topic: id(71), By: "Ada"}
	l, err := f.readTopic(t.Context(), ask)
	must(t, err)
	must(t, f.topicPage(t.Context(), l, ask))
	open := func() {
		t.Helper()
		if f.blocks(t)[id(71)].(object)["props"].(object)["archived"] != nil || text(f.blocks(t)[id(73)]) != "Two levels down." {
			t.Fatal(f.blocks(t))
		}
		if back, _ := f.topic(t, "unarchive", false, 200); back.Changed {
			t.Fatal("an open topic was brought back from an empty page")
		}
	}
	open()
	_, _, err = f.topicFiles(t.Context(), id(71), l)
	must(t, err)
	open()
	f.topic(t, "archive", false, 200)
	meta := f.contentOf(t, id(71))["meta"].(object)
	if n := len(meta["attachments"].([]any)); n != 2 { // the file, and one record
		t.Fatal(n, meta)
	}
	f.topic(t, "unarchive", false, 200)
	if text(f.blocks(t)[id(73)]) != "Two levels down." {
		t.Fatal(f.blocks(t))
	}
}

func TestATopicIsArchivedByTwoAtOnceOnce(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	for _, operation := range []string{"archive", "unarchive"} {
		changed := make(chan bool, 4)
		for range cap(changed) {
			go func() {
				code, raw, err := Post(t.Context(), f.root, TopicsPath, wire(t, TopicAsk{Version: 1, Operation: operation, Page: id(1), Topic: id(71), By: map[string]string{"archive": "Ada"}[operation]}))
				var out TopicMoved
				if err != nil || code != 200 || json.Unmarshal(raw, &out) != nil {
					t.Error(code, string(raw), err)
				}
				changed <- out.Changed
			}()
		}
		n := 0
		for range cap(changed) {
			if <-changed {
				n++
			}
		}
		if n != 1 {
			t.Fatal(operation, n)
		}
	}
	if text(f.blocks(t)[id(73)]) != "Two levels down." {
		t.Fatal(f.blocks(t))
	}
}

func TestATopicComesBackWithoutItsPageAndFromABackup(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	f.topic(t, "archive", false, 200)
	to := filepath.Join(t.TempDir(), "backup")
	_, err := backupOf(t, f.root, to)
	must(t, err)

	// The page with the line is deleted: the topic gets a page of its own.
	f.manage(t, "page.delete", object{"pageId": id(1)})
	would, _ := f.topic(t, "unarchive", true, 200)
	if !would.Apart || would.Page != id(71) || topicOfContent(f.contentOf(t, id(71))) == nil {
		t.Fatal(would)
	}
	f.topic(t, "unarchive", false, 200)
	own := f.contentOf(t, id(71))
	if topicOfContent(own) != nil || text(own["blocks"].(object)[id(73)]) != "Two levels down." {
		t.Fatal(own)
	}
	list, err := f.Server.listed(t.Context())
	must(t, err)
	if len(list.Pages) != 1 || list.Pages[0].ID != id(71) {
		t.Fatal(string(wire(t, list)))
	}
}

func topicOfContent(content object) any { return content["meta"].(object)["topicOf"] }

// What was deleted on the page is cleaned up after seven days. The topic comes
// back whole, from a copy of the space too, and with the answer to its question.
func TestATopicComesBackAfterACleanUpFromABackup(t *testing.T) {
	f, _ := withFiles(t)
	f.launch(t)
	f.commentOn(t, id(73), 80)
	f.topic(t, "archive", false, 200)
	func() {
		f.writer.Lock()
		defer f.writer.Unlock()
		defer f.pause(id(1))()
		v, err := f.owner.ReadToWrite(t.Context(), id(1))
		must(t, err)
		late := uint64(time.Now().UnixMilli()) + 2*pagestore.KeptFor
		must(t, f.owner.DiscardHistory(t.Context(), v, f.local, late))
		v, err = f.owner.ReadToWrite(t.Context(), id(1))
		must(t, err)
		if _, err = f.owner.PurgeDeleted(t.Context(), v, f.local, colabmodel.NewGeneratedID(), late); err != nil {
			t.Fatal(err)
		}
	}()
	if blocks := f.blocks(t); blocks[id(73)] != nil || blocks[id(74)] != nil || blocks[id(71)] == nil {
		t.Fatal(blocks)
	}
	if would, _ := f.topic(t, "unarchive", true, 200); would.Threads != 1 || would.Record {
		t.Fatal(would)
	}
	root := f.crashed(t)
	f.Stop()
	must(t, <-f.done)
	f = serveAt(t, root, f.exe, "") // without its files: the record of the comments cannot be read
	if back, _ := f.topic(t, "unarchive", false, 200); back.Record {
		t.Fatal("the comments are still signed on the page", back)
	}
	blocks := f.blocks(t)
	if text(blocks[id(73)]) != "Two levels down." || text(blocks[id(74)]) != "Ship?" || blocks[id(72)].(object)["parent"] != id(71) {
		t.Fatal(blocks)
	}
	if colabschema.TopicRecordOf(f.contentOf(t, id(71))) == "" {
		t.Fatal("a record that could not be read is gone")
	}
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	if threads := v.Conversations().Threads; len(threads) != 1 || len(threads[0].Comments) == 0 || threads[0].Comments[0].Body != "Is it ready?" {
		t.Fatal(threads)
	}
}

func TestAnAnsweredQuestionIsAnsweredWhenItsTopicIsBack(t *testing.T) {
	f, _ := withFiles(t)
	f.launch(t)
	f.commentOn(t, id(73), 80)
	var answer object
	must(t, json.Unmarshal(wire(t, object{"version": 1, "kind": "comment", "spaceId": f.Space(), "pageId": id(1), "epoch": "1", "senderDevice": f.local.ID, "revision": "1", "deleted": false,
		"deviceName": "Laptop", "at": "2", "messageId": id(95), "thread": object{"writer": f.local.ID, "id": id(80)}, "questionId": id(74), "body": "Friday"}), &answer))
	f.commitPage(t, func(v *page.View) (*page.Publication, error) {
		return f.owner.PrepareOwn(t.Context(), v, f.local, id(96), []page.Record{{Root: "messages", Key: id(95) + ":1", Value: answer}})
	})
	state := func(want string) {
		t.Helper()
		v, err := f.owner.Read(t.Context(), id(1))
		must(t, err)
		states, err := f.owner.QuestionStates(t.Context(), v, true)
		must(t, err)
		if len(states) != 1 || states[0].(object)["state"] != want {
			t.Fatal(string(wire(t, states)))
		}
	}
	state("answered")
	if would, _ := f.topic(t, "archive", true, 200); would.Questions != 0 {
		t.Fatal(would)
	}
	f.topic(t, "archive", false, 200)
	f.topic(t, "unarchive", false, 200)
	state("answered")
}

// An archived topic asks nothing.
func TestAnOpenQuestionWaitsWithItsTopic(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	open := func() (n int) {
		t.Helper()
		list, err := f.Server.listed(t.Context())
		must(t, err)
		var summary struct {
			Open int `json:"needsYou"`
		}
		must(t, json.Unmarshal(list.Pages[0].Summary, &summary))
		return summary.Open
	}
	before := open()
	f.topic(t, "archive", false, 200)
	during := open()
	f.topic(t, "unarchive", false, 200)
	if after := open(); before != 1 || during != 0 || after != 1 {
		t.Fatal(before, during, after)
	}
}

// Both pages are written, or none: a refusal of the second leaves the first.
func TestPagesAreCommittedTogetherOrNotAtAll(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	must(t, f.owner.Create(t.Context(), id(2), f.local, object{"html": "", "meta": object{"title": "Second", "pageType": "blocks"}, "blocks": object{}}))
	f.writer.Lock()
	defer f.writer.Unlock()
	title := func(of, to string) *page.Publication {
		v, err := f.owner.ReadToWrite(t.Context(), of)
		must(t, err)
		meta := maps.Clone(v.Content["meta"].(object))
		meta["title"] = to
		p, err := f.wholeText(t.Context(), v, object{"html": "", "meta": meta, "blocks": v.Content["blocks"]})
		must(t, err)
		return p
	}
	first, late := title(id(1), "Moved"), title(id(2), "Too late")
	must(t, f.commitPages(t.Context(), []*page.Publication{title(id(2), "Earlier")}))
	if err := f.commitPages(t.Context(), []*page.Publication{first, late}); !errors.Is(err, errTopicMoving) && !errors.Is(err, colabstore.ErrConflict) {
		t.Fatal(err)
	}
	if one, two := f.contentOf(t, id(1))["meta"].(object)["title"], f.contentOf(t, id(2))["meta"].(object)["title"]; one != "Typed" || two != "Earlier" {
		t.Fatal(one, two)
	}
	must(t, f.commitPages(t.Context(), []*page.Publication{title(id(1), "Moved"), title(id(2), "With it")}))
	if one, two := f.contentOf(t, id(1))["meta"].(object)["title"], f.contentOf(t, id(2))["meta"].(object)["title"]; one != "Moved" || two != "With it" {
		t.Fatal(one, two)
	}
}

func TestATopicWhosePageIsDeletedSaysSo(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	f.topic(t, "archive", false, 200)
	f.managePage(t, id(71), "page.delete", object{"pageId": id(71)})
	if _, raw := f.topic(t, "unarchive", false, 409); !strings.Contains(raw, `"COLAB_TOPIC_DELETED"`) {
		t.Fatal(raw)
	}
}
