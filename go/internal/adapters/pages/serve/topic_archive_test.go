//go:build colabshare

package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/colabpage"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/remotestore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"github.com/tmt-ninja/tmt/go/test/colabpages"
)

func (f *fixture) topic(t *testing.T, operation string, check bool, want int) (TopicMoved, string) {
	t.Helper()
	ask := TopicAsk{Version: 1, Operation: operation, Page: id(1), Topic: id(71), Check: check}
	if operation == "archive" {
		ask.By = "Ada"
	}
	code, raw, err := Post(t.Context(), f.root, TopicsPath, wire(t, ask))
	must(t, err)
	for range 9 { // as the command does
		if code != 503 || !strings.Contains(string(raw), "COLAB_TOPIC_UNFINISHED") {
			break
		}
		code, raw, err = Post(t.Context(), f.root, TopicsPath, wire(t, ask))
		must(t, err)
	}
	if code != want {
		t.Fatal(code, string(raw))
	}
	var out TopicMoved
	if code == 200 {
		must(t, json.Unmarshal(raw, &out))
	}
	return out, string(raw)
}

// The line says which browser archived it: the serve knows that, so nothing the
// browser sends counts.
func TestABrowserArchivesATopicUnderItsName(t *testing.T) {
	f, _ := withFiles(t)
	f.launch(t)
	f.register(t, 2)
	ask := TopicAsk{Version: 1, Operation: "archive", Page: id(1), Topic: id(71), By: "Somebody else"}
	var out TopicMoved
	must(t, json.Unmarshal(f.request(t, "POST", browserTopicsPath, wire(t, ask), device(t, 2), 200), &out))
	line := f.blocks(t)[id(71)].(object)["props"].(object)["archived"].(object)
	if !out.Archived || !out.Changed || line["by"] != "Laptop" {
		t.Fatal(out, line)
	}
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
	list, err := f.Server.listed(t.Context(), "")
	must(t, err)
	if len(list.Pages) != 1 || list.Pages[0].ID != id(1) || len(list.PageIDs) != 1 {
		t.Fatal(string(wire(t, list)))
	}
	// Who opens it is given its row, as nothing else of the space tells the page's key and sharing.
	list = nil
	must(t, json.Unmarshal(f.request(t, "GET", "/api/pages/with/"+id(71), nil, device(t, 4), 200), &list))
	f.request(t, "GET", "/api/pages/with/"+id(71), nil, nil, 403)
	if len(list.Pages) != 2 || !slices.ContainsFunc(list.Pages, func(p colabstore.CatalogPage) bool { return p.ID == id(71) }) {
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
	_, err = l.remember(page.Conversations{})
	must(t, err)
	_, _, err = f.topicFiles(t.Context(), id(71), l, "")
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

func TestATopicComesBackWithoutItsPage(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	f.topic(t, "archive", false, 200)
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
	// Another tab still has the topic in its list and asks as well.
	if again, _ := f.topic(t, "unarchive", false, 200); again.Changed || !again.Apart || again.Page != id(71) || again.Title != "Launch" {
		t.Fatal(again)
	}
	list, err := f.Server.listed(t.Context(), "")
	must(t, err)
	if len(list.Pages) != 1 || list.Pages[0].ID != id(71) {
		t.Fatal(string(wire(t, list)))
	}
}

// The topic's own page says whether the topic is in it. So one that is only a
// title stays in the list without its page, and one that came back does not
// return to it, even if its comments' record is still there.
func TestATopicsOwnPageSaysWhetherItIsArchived(t *testing.T) {
	f, _ := withFiles(t)
	f.launch(t)
	listed := func() int {
		t.Helper()
		all, err := ArchivedTopics(t.Context(), f.owner, "")
		must(t, err)
		if all.Unread != 0 {
			t.Fatal(all)
		}
		return len(all.Topics)
	}
	f.command(t, object{"op": "insert", "id": id(90), "type": "topic", "parent": "root", "text": "Only a title"})
	title := TopicAsk{Version: 1, Operation: "archive", Page: id(1), Topic: id(90), By: "Ada"}
	l, err := f.readTopic(t.Context(), title)
	must(t, err)
	must(t, f.topicPage(t.Context(), l, title))
	if n := listed(); n != 0 {
		t.Fatal("a page that was only made is listed:", n)
	}
	send := func(ask TopicAsk, want int) (out TopicMoved) {
		t.Helper()
		code, raw, err := Post(t.Context(), f.root, TopicsPath, wire(t, ask))
		must(t, err)
		if code != want {
			t.Fatal(code, string(raw))
		}
		if code == 200 {
			must(t, json.Unmarshal(raw, &out))
		}
		return out
	}
	send(title, 200)
	// The other topic was there and came back, and a record stays that only it has.
	f.commentOn(t, id(73), 80)
	ask := TopicAsk{Version: 1, Operation: "archive", Page: id(1), Topic: id(71), By: "Ada"}
	l, err = f.readTopic(t.Context(), ask)
	must(t, err)
	must(t, f.topicPage(t.Context(), l, ask))
	record := []byte(`{"threads":[{"writer":"` + id(300) + `","id":"` + id(301) + `","comments":[{"body":"Only here."}]}],"asks":[]}`)
	_, err = f.putFiles(t.Context(), id(71), []wantedFile{{colabmodel.NewGeneratedID(), colabschema.TopicRecord, uint64(len(record)), func() ([]byte, error) { return record, nil }}})
	must(t, err)
	f.topic(t, "archive", false, 200)
	if n := listed(); n != 2 {
		t.Fatal(n)
	}
	f.topic(t, "unarchive", false, 200)
	if colabschema.TopicRecordOf(f.contentOf(t, id(71))) == "" {
		t.Fatal("the record is gone, so this test shows nothing")
	}
	if n := listed(); n != 1 {
		t.Fatal(n)
	}
	f.manage(t, "page.delete", object{"pageId": id(1)})
	if n := listed(); n != 1 {
		t.Fatal(n)
	}
	f.topic(t, "unarchive", false, 404)
	title.Operation, title.By = "unarchive", ""
	if back := send(title, 200); !back.Changed || !back.Apart || back.Title != "Only a title" {
		t.Fatal(back)
	}
}

func topicOfContent(content object) any { return content["meta"].(object)["topicOf"] }

// What was deleted on the page is cleaned up after seven days. The topic comes
// back whole, from a copy of the space too, and with the answer to its question.
func TestATopicComesBackAfterACleanUpInACopy(t *testing.T) {
	f, _ := withFiles(t)
	f.launch(t)
	f.commentOn(t, id(73), 80)
	f.topic(t, "archive", false, 200)
	f.cleanUp(t)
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
		list, err := f.Server.listed(t.Context(), "")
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
	if line := f.blocks(t)[id(71)].(object); line["deleted"] == nil {
		t.Fatal("the line leads nowhere", line)
	}
}

func TestDeletingThePageThatATopicLeftKeepsTheTopic(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	f.topic(t, "archive", false, 200)
	f.topic(t, "unarchive", false, 200)
	f.managePage(t, id(71), "page.delete", object{"pageId": id(71)})
	if topic := f.blocks(t)[id(71)].(object); topic["deleted"] != nil || topic["props"].(object)["archived"] != nil {
		t.Fatal(topic)
	}
}

// The line goes with the topic, so a page that takes no edit now keeps both.
func TestATopicWhoseLineCannotGoIsNotDeleted(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	f.topic(t, "archive", false, 200)
	f.manage(t, "page.archive", object{"pageId": id(1)})
	f.refused(t, id(71), "page.delete", object{"pageId": id(71)}, "COLAB_PAGE_ARCHIVED")
	f.manage(t, "page.unarchive", object{"pageId": id(1)})
	f.managePage(t, id(71), "page.delete", object{"pageId": id(71)})
	if line := f.blocks(t)[id(71)].(object); line["deleted"] == nil {
		t.Fatal(line)
	}
}

// lineAndTopic tells whether the line and the topic's own page are there.
func (f *fixture) lineAndTopic(t *testing.T) (line, topic bool) {
	t.Helper()
	topic, err := f.pageThere(t.Context(), id(71))
	must(t, err)
	return f.blocks(t)[id(71)].(object)["deleted"] == nil, topic
}

func TestATopicStaysWhileItsPageIsSharedOrLocked(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	f.topic(t, "archive", false, 200)
	f.owner.Away.Set(id(1), true)
	f.refused(t, id(71), "page.delete", object{"pageId": id(71)}, "COLAB_SHARED")
	f.owner.Away.Set(id(1), false)
	out, err := Publish(t.Context(), f.root, f.exe, id(1), func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
		records, err := v.LockRecords(w.ID, nil, object{"id": id(80), "name": "agent"}, object{"whole": true}, id(81))
		if err != nil {
			return nil, err
		}
		return o.PrepareOwn(t.Context(), v, w, colabmodel.NewGeneratedID(), records)
	})
	if err != nil || out.Status != "committed" {
		t.Fatal(out, err)
	}
	f.refused(t, id(71), "page.delete", object{"pageId": id(71)}, "COLAB_TOPIC_LOCKED")
	if line, topic := f.lineAndTopic(t); !line || !topic {
		t.Fatal(line, topic)
	}
}

// The page is archived after the deletion was asked for and before it starts.
func TestATopicStaysWhenItsPageIsArchivedMeanwhile(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	f.topic(t, "archive", false, 200)
	release := f.sharing.lock(id(1))
	c, err := f.Catalog(t.Context())
	must(t, err)
	body := wire(t, Management{Space: f.Space(), Page: id(71), Revision: c.Revision, ID: newTestID(t), Operation: "page.delete", Payload: encode(wire(t, object{"pageId": id(71)}))})
	answer := make(chan string, 1)
	go func() {
		code, raw, err := Post(t.Context(), f.root, ManagementPath, body)
		answer <- fmt.Sprint(code, string(raw), err)
	}()
	f.manage(t, "page.archive", object{"pageId": id(1)})
	select {
	case got := <-answer:
		t.Fatal("did not wait for the page: ", got)
	default:
	}
	release()
	if got := <-answer; !strings.Contains(got, "COLAB_PAGE_ARCHIVED") {
		t.Fatal(got)
	}
	if line, topic := f.lineAndTopic(t); !line || !topic {
		t.Fatal(line, topic)
	}
}

// Whichever of the two writes fails, neither is made.
func TestATopicAndItsLineAreDeletedInOneStep(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	f.topic(t, "archive", false, 200)
	db := f.database(t)
	for name, on := range map[string]string{
		"the line":  "receipts WHEN NEW.page='" + id(1) + "'",
		"the topic": "page_deletions",
	} {
		_, err := db.Exec("CREATE TRIGGER cut BEFORE INSERT ON " + on + " BEGIN SELECT RAISE(ABORT,'cut'); END")
		must(t, err)
		c, err := f.Catalog(t.Context())
		must(t, err)
		body := wire(t, Management{Space: f.Space(), Page: id(71), Revision: c.Revision, ID: newTestID(t), Operation: "page.delete", Payload: encode(wire(t, object{"pageId": id(71)}))})
		if code, raw, err := Post(t.Context(), f.root, ManagementPath, body); err != nil || code == 200 {
			t.Fatal(name, code, string(raw), err)
		}
		if line, topic := f.lineAndTopic(t); !line || !topic {
			t.Fatal(name, line, topic)
		}
		_, err = db.Exec("DROP TRIGGER cut")
		must(t, err)
	}
	f.managePage(t, id(71), "page.delete", object{"pageId": id(71)})
	if line, topic := f.lineAndTopic(t); line || topic {
		t.Fatal(line, topic)
	}
}

// The page with the line is looked up before the locks are taken. A lookup that
// failed, or that somebody overtook, deletes nothing.
func TestATopicIsNotDeletedWithoutThePageOfItsLine(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	f.topic(t, "archive", false, 200)
	erase := func(home string) error {
		c, err := f.Catalog(t.Context())
		must(t, err)
		_, err = f.commitManagement(t.Context(), wire(t, Management{Space: f.Space(), Page: id(71), Revision: c.Revision, ID: newTestID(t), Operation: "page.delete", Payload: encode(wire(t, object{"pageId": id(71)}))}), "", home)
		return err
	}
	if err := erase(""); !errors.Is(err, colabstore.ErrConflict) {
		t.Fatal("deleted while its line stayed", err)
	}
	if line := f.blocks(t)[id(71)].(object); line["deleted"] != nil {
		t.Fatal(line)
	}
	f.topic(t, "unarchive", false, 200)
	if err := erase(id(1)); !errors.Is(err, colabstore.ErrConflict) {
		t.Fatal("deleted as archived after it was brought back", err)
	}
	if topic := f.blocks(t)[id(71)].(object); topic["deleted"] != nil {
		t.Fatal(topic)
	}
}

func TestAnArchivedTopicIsOnlyBroughtBackOrDeleted(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	f.topic(t, "archive", false, 200)
	for operation, payload := range map[string]object{
		"retention.set": {"pageId": id(71), "days": json.Number("3")},
		"page.history":  {"pageId": id(71), "mode": "current"},
		"page.archive":  {"pageId": id(71)},
		"page.share":    {"pageId": id(71), "mode": "link"},
		"epoch.advance": {"pageId": id(71)},
	} {
		f.refused(t, id(71), operation, payload, "COLAB_TOPIC_ARCHIVED")
	}
}

func (f *fixture) refused(t *testing.T, page, operation string, payload object, want string) {
	t.Helper()
	c, err := f.Catalog(t.Context())
	must(t, err)
	body := wire(t, Management{Space: f.Space(), Page: page, Revision: c.Revision, ID: newTestID(t), Operation: operation, Payload: encode(wire(t, payload))})
	code, raw, err := Post(t.Context(), f.root, ManagementPath, body)
	if err != nil || code != 409 || !strings.Contains(string(raw), `"`+want+`"`) {
		t.Fatal(operation, code, string(raw), err)
	}
}

// At the limit of files a refusal comes before the topic has a page, and what a
// try listed that was cut off does not stand in the way of the next one.
func TestATopicWithAsManyFilesAsAPageTakes(t *testing.T) {
	f, _ := withFiles(t)
	f.launch(t)
	f.manyFiles(t, 0, colabmodel.DocumentAttachments)
	f.commentOn(t, id(73), 80)
	pages := func() int {
		t.Helper()
		c, err := f.Catalog(t.Context())
		must(t, err)
		return len(c.Pages)
	}
	for _, check := range []bool{true, false} {
		if _, raw := f.topic(t, "archive", check, 409); !strings.Contains(raw, `"COLAB_CAPACITY"`) || pages() != 1 {
			t.Fatal(raw, pages())
		}
	}
	// One fewer, and the record has room.
	f.command(t, object{"op": "delete", "id": id(200)})
	ask := TopicAsk{Version: 1, Operation: "archive", Page: id(1), Topic: id(71), By: "Ada"}
	stage := func() {
		t.Helper()
		l, err := f.readTopic(t.Context(), ask)
		must(t, err)
		_, err = l.remember(page.Conversations{})
		must(t, err)
		must(t, f.topicPage(t.Context(), l, ask))
		_, _, err = f.topicFiles(t.Context(), id(71), l, "")
		must(t, err)
		if n := len(f.contentOf(t, id(71))["meta"].(object)["attachments"].([]any)); n != colabmodel.DocumentAttachments {
			t.Fatal(n)
		}
	}
	stage()
	stage() // the same again
	f.commentOn(t, id(73), 90)
	stage() // with another record
	f.topic(t, "archive", false, 200)
	if got, err := f.Server.fileOf(t.Context(), id(71), colabschema.TopicRecordOf(f.contentOf(t, id(71)))); err != nil || strings.Count(string(got), "Is it ready?") != 2 {
		t.Fatal(string(got), err)
	}
}

// Many files can take longer than one request may. It says so before that time is
// over, and the next one goes on.
func TestATopicsFilesGoOnWhereTheTimeEnded(t *testing.T) {
	f, _ := withFiles(t)
	var files []wantedFile
	for n := range 20 {
		files = append(files, wantedFile{id(400 + n), "part.txt", 1, func() ([]byte, error) { return []byte{byte(n)}, nil }})
	}
	listed := func() int {
		t.Helper()
		meta := f.contentOf(t, id(1))["meta"].(object)
		return len(meta["attachments"].([]any))
	}
	short, stop := context.WithTimeout(t.Context(), topicStep-time.Second)
	defer stop()
	if _, err := f.putFiles(short, id(1), files); !errors.Is(err, errTopicUnfinished) || listed() != 16 {
		t.Fatal(err, listed())
	}
	if _, err := f.putFiles(short, id(1), files); err != nil || listed() != len(files) {
		t.Fatal(err, listed())
	}
}

// manyFiles puts the files from one number to another into the topic.
func (f *fixture) manyFiles(t *testing.T, from, to int) {
	t.Helper()
	files, ops := []wantedFile{}, []any{}
	for n := from; n < to; n++ {
		file := id(400 + n)
		files = append(files, wantedFile{file, "part.txt", 1, func() ([]byte, error) { return []byte{byte(n)}, nil }})
		ops = append(ops, object{"op": "insert", "id": id(200 + n), "type": "image", "parent": id(71), "props": fileProps(file)})
	}
	_, err := f.putFiles(t.Context(), id(1), files)
	must(t, err)
	_, err = Edit(t.Context(), f.root, f.exe, id(1), colabmodel.NewGeneratedID(), func(*page.View) (colabdecoder.ContentEdit, error) {
		return colabdecoder.ContentEdit{Structured: object{"kind": "blocks", "action": "block.batch", "body": object{"ops": ops}}}, nil
	})
	must(t, err)
}

func TestATopicStaysArchivedWhileAnAgentIsAtWorkAroundIt(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	f.topic(t, "archive", false, 200)
	lock := func(release []string, target object) string {
		t.Helper()
		made := colabmodel.NewGeneratedID()
		f.commitPage(t, func(v *page.View) (*page.Publication, error) {
			var holder object
			if target != nil {
				holder = object{"id": id(9), "name": "Robin"}
			}
			records, err := v.LockRecords(f.local.ID, release, holder, target, made)
			if err != nil {
				return nil, err
			}
			return f.owner.PrepareOwn(t.Context(), v, f.local, colabmodel.NewGeneratedID(), records)
		})
		return made
	}
	var last []string
	for _, target := range []object{{"blocks": []any{id(71)}}, {"whole": true}} {
		last = []string{lock(last, target)}
		before := [2]string{string(wire(t, f.contentOf(t, id(1)))), string(wire(t, f.contentOf(t, id(71))))}
		for _, check := range []bool{true, false} {
			if _, raw := f.topic(t, "unarchive", check, 409); !strings.Contains(raw, `"COLAB_TOPIC_LOCKED"`) {
				t.Fatal(target, raw)
			}
		}
		if after := [2]string{string(wire(t, f.contentOf(t, id(1)))), string(wire(t, f.contentOf(t, id(71))))}; after != before {
			t.Fatal(target, "changed a page")
		}
	}
	lock(last, nil)
	f.topic(t, "unarchive", false, 200)
}

// The record can be the only copy of a comment. The next archive takes it along,
// and does not begin when it cannot be read.
// With as many files as a page takes beside it, a record that says the same as
// before needs no second place, and one that says more does.
func TestARecordThatIsTheOnlyCopyStays(t *testing.T) {
	f, _ := withFiles(t)
	f.launch(t)
	f.manyFiles(t, 0, colabmodel.DocumentAttachments-2)
	f.commentOn(t, id(73), 80)
	ask := TopicAsk{Version: 1, Operation: "archive", Page: id(1), Topic: id(71), By: "Ada"}
	l, err := f.readTopic(t.Context(), ask)
	must(t, err)
	must(t, f.topicPage(t.Context(), l, ask))
	put := func(record string) {
		t.Helper()
		_, err := f.putFiles(t.Context(), id(71), []wantedFile{{colabmodel.NewGeneratedID(), colabschema.TopicRecord, uint64(len(record)), func() ([]byte, error) { return []byte(record), nil }}})
		must(t, err)
	}
	put(`{"threads":[{"writer":"` + id(300) + `","id":"` + id(301) + `","comments":[{"body":"Only here."}]}],"asks":[]}`)
	saved := func() string {
		t.Helper()
		raw, err := f.Server.fileOf(t.Context(), id(71), colabschema.TopicRecordOf(f.contentOf(t, id(71))))
		must(t, err)
		return string(raw)
	}
	for turn := range 2 {
		if turn == 1 {
			f.manyFiles(t, colabmodel.DocumentAttachments-2, colabmodel.DocumentAttachments-1)
			f.topic(t, "archive", true, 200)
		}
		f.topic(t, "archive", false, 200)
		if got := saved(); strings.Count(got, "Only here.") != 1 || strings.Count(got, "Is it ready?") != 1 {
			t.Fatal(got)
		}
		if back, _ := f.topic(t, "unarchive", false, 200); !back.Record {
			t.Fatal(back)
		}
		// The page has its files once, however often the topic goes and comes.
		if n := len(f.contentOf(t, id(1))["meta"].(object)["attachments"].([]any)); n != colabmodel.DocumentAttachments-2+turn {
			t.Fatal(n)
		}
		if text := string(wire(t, f.blocks(t)[id(200)])); !strings.Contains(text, id(400)) {
			t.Fatal(text)
		}
	}
	v, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	if raw := string(wire(t, v.Conversations())); strings.Contains(raw, "Only here.") {
		t.Fatal("a record became a comment:", raw)
	}
	f.commentOn(t, id(73), 90)
	for _, check := range []bool{true, false} {
		if _, raw := f.topic(t, "archive", check, 409); !strings.Contains(raw, `"COLAB_CAPACITY"`) {
			t.Fatal(raw)
		}
	}
	if got := saved(); strings.Count(got, "Only here.") != 1 {
		t.Fatal(got)
	}
}

func TestARecordThatCannotBeReadIsNotReplaced(t *testing.T) {
	f, _ := withFiles(t)
	f.launch(t)
	f.commentOn(t, id(73), 80)
	ask := TopicAsk{Version: 1, Operation: "archive", Page: id(1), Topic: id(71), By: "Ada"}
	l, err := f.readTopic(t.Context(), ask)
	must(t, err)
	must(t, f.topicPage(t.Context(), l, ask))
	_, err = f.putFiles(t.Context(), id(71), []wantedFile{{id(310), colabschema.TopicRecord, 4, func() ([]byte, error) { return []byte("torn"), nil }}})
	must(t, err)
	if _, raw := f.topic(t, "archive", false, 503); !strings.Contains(raw, `"COLAB_TOPIC_FILES"`) {
		t.Fatal(raw)
	}
	if colabschema.TopicRecordOf(f.contentOf(t, id(71))) != id(310) || f.blocks(t)[id(71)].(object)["props"].(object)["archived"] != nil {
		t.Fatal("changed something")
	}
}

// A page leaves the topics' pages with the write that makes it an ordinary one.
func TestATopicsPageBecomesOrdinaryInOneStep(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	f.topic(t, "archive", false, 200)
	f.manage(t, "page.delete", object{"pageId": id(1)})
	prepare := func() *page.Publication {
		t.Helper()
		v, err := f.owner.ReadToWrite(t.Context(), id(71))
		must(t, err)
		meta := maps.Clone(v.Content["meta"].(object))
		delete(meta, "topicOf")
		pub, err := f.wholeText(t.Context(), v, object{"html": "", "meta": meta, "blocks": v.Content["blocks"]})
		must(t, err)
		pub.EndsTopic = true
		return pub
	}
	hidden := func() bool {
		t.Helper()
		topic, err := f.owner.Store.TopicPage(t.Context(), id(71))
		must(t, err)
		return topic
	}
	f.writer.Lock()
	pub := prepare()
	ended, stop := context.WithCancel(t.Context())
	stop()
	_, _, err := f.owner.CommitTogether(ended, pub)
	f.writer.Unlock()
	if err == nil || !hidden() || topicOfContent(f.contentOf(t, id(71))) == nil {
		t.Fatal("cut off, the page is half an ordinary one", err)
	}
	f.topic(t, "unarchive", false, 200)
	if hidden() || topicOfContent(f.contentOf(t, id(71))) != nil {
		t.Fatal("the page is still a topic's")
	}
}

// cleanUp does on the page what happens seven days after a deletion.
func (f *fixture) cleanUp(t *testing.T) {
	t.Helper()
	f.writer.Lock()
	defer f.writer.Unlock()
	defer f.pause(id(1))()
	v, err := f.owner.ReadToWrite(t.Context(), id(1))
	must(t, err)
	late := uint64(time.Now().UnixMilli()) + 2*colabpage.KeptFor
	must(t, f.owner.DiscardHistory(t.Context(), v, f.local, late))
	v, err = f.owner.ReadToWrite(t.Context(), id(1))
	must(t, err)
	if _, err = f.owner.PurgeDeleted(t.Context(), v, f.local, colabmodel.NewGeneratedID(), late); err != nil {
		t.Fatal(err)
	}
}

// A backup, opened with its key file and with the files' list put back, has the
// topic whole after the page was cleaned up. Without the list its text and its comments come back all the same.
func TestATopicComesBackFromABackup(t *testing.T) {
	f, attach := withFiles(t)
	f.launch(t)
	data := bytes.Repeat([]byte("plan "), 1000)
	file := attach("plan.txt", data)
	f.command(t, object{"op": "insert", "id": id(75), "type": "image", "parent": id(71), "props": fileProps(file)})
	f.commentOn(t, id(73), 80)
	f.topic(t, "archive", false, 200)
	f.cleanUp(t)
	folder, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	must(t, os.Chmod(folder, 0o700))
	files := filepath.Join(folder, "objects.db")
	copied, err := remotestore.BackupObjects(t.Context(), f.root, files)
	must(t, err)
	to := filepath.Join(t.TempDir(), "backup")
	report, err := Backup(t.Context(), f.root, f.exe, remoteCore(t, `cp "`+files+`" "$5"; chmod 600 "$5"; printf '`+string(wire(t, copied))+`'`), to)
	must(t, err)
	core, key := f.core, f.root+".keys"
	f.Stop()
	must(t, <-f.done)

	for name, withList := range map[string]bool{"whole": true, "without the list of files": false} {
		base, err := os.MkdirTemp("", "cs-")
		must(t, err)
		t.Cleanup(func() { must(t, colabpages.RemoveAll(base)) })
		root := filepath.Join(base, "data")
		must(t, os.CopyFS(root, os.DirFS(report.Folder)))
		must(t, os.Remove(filepath.Join(root, "remote", "objects.db")))
		if withList {
			raw, err := os.ReadFile(filepath.Join(report.Folder, "remote", "objects.db"))
			must(t, err)
			must(t, os.WriteFile(filepath.Join(root, "remote", "objects.db"), raw, 0o600))
		}
		if _, err = os.Stat(key); err == nil {
			must(t, os.CopyFS(root+".keys", os.DirFS(key)))
		}
		must(t, private(base))
		r := serveAt(t, root, f.exe, core)
		list, err := r.Server.listed(t.Context(), "")
		must(t, err)
		if len(list.Pages) != 1 || r.blocks(t)[id(73)] != nil {
			t.Fatal(name, "the backup is not of the cleaned page with a hidden topic", list.Pages)
		}
		if withList {
			r.remoteFiles(t)
		}
		if back, _ := r.topic(t, "unarchive", false, 200); !back.Changed || back.Record || back.Files != 1 {
			t.Fatal(name, back)
		}
		blocks := r.blocks(t)
		if text(blocks[id(73)]) != "Two levels down." || blocks[id(73)].(object)["parent"] != id(72) || text(blocks[id(74)]) != "Ship?" || blocks[id(75)].(object)["parent"] != id(71) {
			t.Fatal(name, blocks)
		}
		shown := blocks[id(75)].(object)["props"].(object)["files"].([]any)[0].(object)["href"].(string)
		if got, err := r.Server.fileOf(t.Context(), id(1), strings.TrimPrefix(shown, "colab-attachment:")); withList && (err != nil || !bytes.Equal(got, data)) {
			t.Fatal(name, err)
		}
		if kept := colabschema.TopicRecordOf(r.contentOf(t, id(71))) != ""; kept == withList {
			t.Fatal(name, "the record that could not be read has to stay, and only that one", kept)
		}
		v, err := r.owner.Read(t.Context(), id(1))
		must(t, err)
		if threads := v.Conversations().Threads; len(threads) != 1 || threads[0].Comments[0].Body != "Is it ready?" {
			t.Fatal(name, threads)
		}
	}
}

// private gives a copied data folder the modes that the stores ask for.
func private(folder string) error {
	return filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return os.Chmod(path, 0o700)
		}
		return os.Chmod(path, 0o600)
	})
}

// No archived topic is ever without a way to it: not when its line was deleted,
// and not when its page was.
func TestEveryArchivedTopicIsInTheList(t *testing.T) {
	f := typedFixture(t)
	f.launch(t)
	list := func(of string) []ArchivedTopic {
		t.Helper()
		got, err := ArchivedTopics(t.Context(), f.owner, of)
		must(t, err)
		if got.Unread != 0 {
			t.Fatal(got)
		}
		return got.Topics
	}
	if got := list(""); len(got) != 0 {
		t.Fatal(got)
	}
	f.topic(t, "archive", false, 200)
	code := f.blocks(t)[id(71)].(object)["props"].(object)["code"]
	got := list(id(1))
	if len(got) != 1 || got[0].Topic != id(71) || got[0].Page != id(1) || got[0].Title != "Launch" || got[0].Code != code || got[0].Gone || len(list(id(2))) != 0 {
		t.Fatal(got, code)
	}
	var sent Topics
	must(t, json.Unmarshal(f.request(t, "GET", browserTopicsPath, nil, device(t, 2), 200), &sent))
	if len(sent.Topics) != 1 || sent.Topics[0] != got[0] {
		t.Fatal(sent)
	}
	f.topic(t, "unarchive", false, 200)
	if got = list(""); len(got) != 0 {
		t.Fatal("a topic that is back is listed:", got)
	}
	f.topic(t, "archive", false, 200)
	f.command(t, object{"op": "delete", "id": id(71)})
	if got = list(""); len(got) != 1 || got[0].Gone {
		t.Fatal("a deleted line hides the topic:", got)
	}
	f.manage(t, "page.delete", object{"pageId": id(1)})
	if got = list(""); len(got) != 1 || !got[0].Gone || got[0].Title != "Launch" || got[0].Code != code {
		t.Fatal(got)
	}
	f.topic(t, "unarchive", false, 200)
	if got = list(""); len(got) != 0 {
		t.Fatal("the topic has a page of its own:", got)
	}
}
