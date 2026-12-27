package serve

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pagedecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pageowner"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/shares"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore/pagestore"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

// agentSpace is a served space beside a Core that lists what a test says.
type agentSpace struct {
	*fixture
	dir string
}

func agentsBeside(t *testing.T, f *fixture) *agentSpace {
	t.Helper()
	return &agentSpace{f, coreDir(t)}
}

// The person is id(83). A squad's room has the members that a.room gave it. A
// test that makes the file "slow" finds "asked" once a squad's room is read,
// which is after the pages were, and ends the wait with "go". A Core without a
// list leaves "unlisted" when it is asked for one. A file "stuck-list" or
// "stuck-room" makes that answer come after its caller gave up.
func coreDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	must(t, os.WriteFile(dir+"/core", fmt.Appendf(nil, `#!/bin/sh
set -eu
cd "$(dirname "$0")"
if test "$*" = "ls --json"; then
	if ! test -e list; then : > unlisted; exit 1; fi
	if test -e stuck-list; then sleep 8; fi
	cat list
	exit "$(cat code 2>/dev/null || echo 0)"
fi
test "$*" = api
request="$(cat)"
case "$request" in
*user.person*) echo '{"person":{"identityId":"%s"}}' ;;
*rooms.roster*)
	if test -e slow; then
		: > asked
		n=0
		while test ! -e go && test $n -lt 80; do sleep 0.05; n=$((n+1)); done
	fi
	if test -e stuck-room; then sleep 8; fi
	room="${request#*\"squad-}"
	room="room-${room%%%%\"*}"
	if test -e "$room"; then cat "$room"; else echo '{"members":[]}'; fi ;;
*) exit 1 ;;
esac
`, id(83)), 0700))
	return dir
}

func saved(n int, name string) object {
	return object{"id": id(n), "name": name, "lifetime": "saved"}
}

func (a *agentSpace) list(t *testing.T, rows ...object) {
	t.Helper()
	must(t, os.WriteFile(a.dir+"/list", wire(t, object{"identities": rows}), 0600))
}

func (a *agentSpace) sync(t *testing.T) object {
	t.Helper()
	out, err := SyncAgents(t.Context(), a.root, a.fixture.exe, a.dir+"/core")
	must(t, err)
	return out
}

func (a *agentSpace) pageOf(n int) string { return ownAgentPage(a.Space(), id(n)) }

// rowsOf has the pages of one kind of row, and fails on one that says more or less.
func rowsOf(t *testing.T, report object, group string) (pages []string) {
	t.Helper()
	rows, _ := report[group].([]object)
	for _, row := range rows {
		if group == "archived" || group == "restored" {
			if len(row) != 3 || row["agentId"] == "" || row["name"] == "" {
				t.Error(group, row)
			}
		}
		pages = append(pages, str(row["pageId"]))
	}
	return pages
}

func (a *agentSpace) archived(t *testing.T) map[string]bool {
	t.Helper()
	c, err := a.Catalog(t.Context())
	must(t, err)
	all := map[string]bool{}
	for _, p := range c.Pages {
		all[p.ID] = p.Archived
	}
	return all
}

// change writes one content edit straight through the owner.
func (a *agentSpace) change(t *testing.T, id string, w page.Writer, kind, action string, body object) {
	t.Helper()
	a.writer.Lock()
	defer a.writer.Unlock()
	v, err := a.owner.Read(t.Context(), id)
	must(t, err)
	edit := object{"kind": kind, "action": action, "body": body}
	attribute(edit, w.ID)
	p, err := a.owner.PrepareContent(t.Context(), v, w, pagemodel.NewGeneratedID(), pagedecoder.ContentEdit{Structured: edit})
	must(t, err)
	_, _, err = a.owner.Commit(t.Context(), p)
	must(t, err)
}

func (a *agentSpace) says(t *testing.T, id string, records func(*page.View) []page.Record) {
	t.Helper()
	a.writer.Lock()
	defer a.writer.Unlock()
	v, err := a.owner.Read(t.Context(), id)
	must(t, err)
	p, err := a.owner.PrepareOwn(t.Context(), v, a.local, pagemodel.NewGeneratedID(), records(v))
	must(t, err)
	_, _, err = a.owner.Commit(t.Context(), p)
	must(t, err)
}

// record is one record of a discussion, in the form that the store reads back.
func (a *agentSpace) record(t *testing.T, on, root, key string, more object) func(*page.View) []page.Record {
	t.Helper()
	all := object{"version": 1, "spaceId": a.Space(), "pageId": on, "epoch": "1", "senderDevice": a.local.ID, "revision": "1", "deleted": false, "deviceName": "Laptop", "at": "2"}
	for k, v := range more {
		all[k] = v
	}
	var value object
	must(t, json.Unmarshal(wire(t, all), &value))
	return func(*page.View) []page.Record { return []page.Record{{Root: root, Key: key, Value: value}} }
}

func (a *agentSpace) lock(t *testing.T, on string, release bool) {
	t.Helper()
	made := pagemodel.NewGeneratedID()
	take := func(free []string, holder, target object, id string) {
		a.says(t, on, func(v *page.View) []page.Record {
			records, err := v.LockRecords(a.local.ID, free, holder, target, id)
			must(t, err)
			return records
		})
	}
	take(nil, object{"id": id(70), "name": "helper"}, object{"whole": true}, made)
	if release {
		take([]string{made}, nil, nil, "")
	}
}

// tab opens a page as a browser does, which reads a frame of any size.
func (a *agentSpace) tab(t *testing.T, on string) *openTab {
	t.Helper()
	c := a.dial(t, 4, boardProtocol)
	c.SetReadLimit(frameLimit)
	tab := a.openTabOn(t, c, id(4), on)
	tab.next("board-ready")
	return tab
}

// raw changes a database that is served, as another process could.
func (a *agentSpace) raw(t *testing.T, name, query string, args ...any) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(a.root, "colab", name)+"?_pragma=busy_timeout(5000)")
	must(t, err)
	defer db.Close()
	_, err = db.Exec(query, args...)
	must(t, err)
}

// keptKind makes one thing on a page. Each keeps the page of an agent that left.
// live says that it is only in the memory of the serve.
type keptKind struct {
	name string
	live bool
	make func(t *testing.T, a *agentSpace, page string)
}

func inSpace(name, query string) keptKind {
	return keptKind{name: name, make: func(t *testing.T, a *agentSpace, page string) {
		a.raw(t, "space.db", query, page)
	}}
}

func inContent(name, kind, action string, body object) keptKind {
	return keptKind{name: name, make: func(t *testing.T, a *agentSpace, page string) {
		a.change(t, page, a.local, kind, action, body)
	}}
}

func managed(name, operation string, fields object) keptKind {
	return keptKind{name: name, make: func(t *testing.T, a *agentSpace, page string) {
		all := object{"pageId": page}
		for k, v := range fields {
			all[k] = v
		}
		a.managePage(t, page, operation, all)
	}}
}

func inShares(name string, change func(w *shares.Workspaces, page string)) keptKind {
	return keptKind{name: name, make: func(t *testing.T, a *agentSpace, page string) {
		_, err := shares.Change(t.Context(), a.root, func(w *shares.Workspaces) error { change(w, page); return nil })
		must(t, err)
	}}
}

func oneBlock(kind string) object {
	return object{"ops": []any{object{"op": "insert", "id": id(3001), "type": kind, "text": "Words"}}}
}

func keptKinds() []keptKind {
	return []keptKind{
		// The content.
		inContent("a block", "blocks", "block.batch", oneBlock("paragraph")),
		inContent("a question", "blocks", "block.batch", object{"ops": []any{object{"op": "insert", "id": id(3001), "type": "question", "text": "Ship?", "props": object{"description": "Why"}}}}),
		inContent("a topic", "blocks", "block.batch", oneBlock("topic")),
		{name: "a removed block", make: func(t *testing.T, a *agentSpace, page string) {
			a.change(t, page, a.local, "blocks", "block.batch", oneBlock("paragraph"))
			a.change(t, page, a.local, "blocks", "block.batch", object{"ops": []any{object{"op": "delete", "id": id(3001)}}})
		}},
		inContent("another title", "title", "page.title", object{"title": "Mine"}),
		inContent("a page state", "pagestate", "page.state", object{"state": "done"}),
		inContent("a priority", "workfields", "page.set", object{"priority": "high"}),
		inContent("a team", "workfields", "page.set", object{"team": "tmt-docs"}),
		inContent("another owner", "workfields", "page.set", object{"owner": object{"id": id(82), "name": "loose"}}),
		inContent("an icon", "icon", "page.icon", object{"icon": "🚀"}),
		inContent("a sub-page", "work", "subpage.attach", object{"pageId": id(1)}),
		{name: "content of another writer", make: func(t *testing.T, a *agentSpace, page string) {
			title := boundAgent(a.fixture.read(t, page)).Name
			for _, to := range []string{"Mine", title} {
				a.change(t, page, otherDevice, "title", "page.title", object{"title": to})
			}
		}},
		// What is said about it.
		{name: "a comment", make: func(t *testing.T, a *agentSpace, page string) {
			a.says(t, page, a.record(t, page, "messages", id(60)+":1", object{"kind": "comment", "messageId": id(60), "thread": object{"writer": a.local.ID, "id": a.local.ID}, "body": "hello"}))
		}},
		{name: "a thread", make: func(t *testing.T, a *agentSpace, page string) {
			a.says(t, page, a.record(t, page, "threads", id(61)+":1", object{"kind": "thread", "threadId": id(61), "anchor": nil, "resolved": false}))
		}},
		{name: "a message to an agent", make: func(t *testing.T, a *agentSpace, page string) {
			a.says(t, page, a.record(t, page, "intents", id(62), object{"kind": "later-ask"}))
		}},
		{name: "a reply", make: func(t *testing.T, a *agentSpace, page string) {
			a.says(t, page, a.record(t, page, "replies", id(63), object{"kind": "later-reply"}))
		}},
		{name: "a lock that somebody holds", make: func(t *testing.T, a *agentSpace, page string) { a.lock(t, page, false) }},
		// Who may see it.
		managed("a share by link", "page.share", object{"mode": "link"}),
		managed("a public page", "page.share", object{"mode": "public"}),
		managed("a history mode", "page.history", object{"mode": "current"}),
		managed("a time to keep", "retention.set", object{"days": 7}),
		managed("an earlier key", "epoch.advance", nil),
		{name: "a link", make: func(t *testing.T, a *agentSpace, page string) {
			seed := [32]byte{9}
			a.managePage(t, page, "link.add", object{"linkId": id(64), "role": "viewer", "pages": []string{page}, "seed": encode(seed[:])})
		}},
		{name: "a guest", make: func(t *testing.T, a *agentSpace, page string) {
			must(t, a.owner.Pages.Local.InviteGuest(t.Context(), pagestore.Guest{Member: id(guestMember), Page: page, Name: "Sam", Invite: id(65), Expires: 9e12, Invited: 1}))
		}},
		{name: "text on a share service", live: true, make: func(_ *testing.T, a *agentSpace, page string) { a.owner.Away.Set(page, true) }},
		{name: "a share that is at work", live: true, make: func(t *testing.T, a *agentSpace, page string) { t.Cleanup(a.sharing.lock(page)) }},
		inShares("a page on a share service", func(w *shares.Workspaces, page string) {
			w.Pages = append(w.Pages, shares.Page{ID: page, State: shares.Starting})
		}),
		inShares("an earlier share", func(w *shares.Workspaces, page string) {
			w.Unconfirmed = append(w.Unconfirmed, shares.Page{ID: page})
		}),
		inShares("a copy that was left", func(w *shares.Workspaces, page string) {
			w.Left = append(w.Left, shares.Left{Page: page})
		}),
		// The space's tables.
		{name: "a project", make: func(t *testing.T, a *agentSpace, page string) {
			must(t, a.owner.Store.SetProjects(t.Context(), []spacestore.ProjectChange{{Page: page, Projects: []string{"docs"}}}))
		}},
		{name: "a pin", make: func(t *testing.T, a *agentSpace, page string) {
			must(t, a.owner.Store.SetPinned(t.Context(), page, true))
		}},
		inSpace("a place in a project's order", "UPDATE project_meta SET order_items=json_array(?) WHERE name='docs'"),
		inSpace("a file that nothing shows", "INSERT INTO attachment_unreferenced VALUES(?,'"+fmt.Sprintf("%064d", 1)+"',1,1)"),
		inSpace("an answer form", "INSERT INTO answer_forms VALUES(?,'w','m',NULL)"),
		inSpace("a decided edit", "INSERT INTO edit_decisions(page,epoch,writer,operation,state) VALUES(?,'1','w','o','refused')"),
		inSpace("a cloud copy", "INSERT INTO cloud_publications VALUES(?,'1','s',zeroblob(32),'u','0','0')"),
		inSpace("a copy for a link", "INSERT INTO link_publications VALUES(?,'l')"),
		inSpace("a cloud row", "INSERT INTO cloud_page_rows VALUES(?,'1',1)"),
		inSpace("a numbered part", "INSERT INTO work_numbers VALUES(?||':part','ZZ',1)"),
		inSpace("work that was seen", "INSERT INTO work_observed VALUES(?,'done',1)"),
		inSpace("a pull request it does not count", "INSERT INTO work_title_exclusions VALUES(?,'r',1)"),
		inSpace("history that was dropped", "UPDATE pages SET history_reclaimed_at_ms=1 WHERE page=?"),
		{name: "a row of a later release", make: func(t *testing.T, a *agentSpace, page string) {
			a.raw(t, "space.db", "CREATE TABLE later(page TEXT)")
			a.raw(t, "space.db", "INSERT INTO later VALUES(?)", page)
		}},
		// The other stores.
		{name: "a removed block that the page store has", make: func(t *testing.T, a *agentSpace, page string) {
			a.raw(t, pagestore.DatabaseName, "INSERT INTO trash VALUES(?,'b','b',NULL,1,1,x'00',NULL)", page)
		}},
		{name: "an earlier version", make: func(t *testing.T, a *agentSpace, page string) {
			a.raw(t, pagestore.DatabaseName, "INSERT INTO versions VALUES(?,'b',1,9000000000000,'p',1,x'00',NULL)", page)
		}},
		{name: "a board", make: func(t *testing.T, a *agentSpace, page string) {
			tab := a.tab(t, page)
			tab.joinBoard("chat", id(41), "0")
			tab.draws("chat", 1, boxNamed("a"))
			tab.sees()
			must(t, tab.c.CloseNow())
		}},
		{name: "a board that somebody has open", live: true, make: func(t *testing.T, a *agentSpace, page string) {
			a.tab(t, page).joinBoard("chat", id(42), "0")
		}},
		{name: "a staged file", make: func(t *testing.T, a *agentSpace, page string) {
			slots, err := a.slots()
			must(t, err)
			_, err = slots.Stage(page, "plan.txt", "", []byte("plan"), uint64(time.Now().UnixMilli()))
			must(t, err)
		}},
		{name: "a change that waits", live: true, make: func(_ *testing.T, a *agentSpace, page string) {
			a.gate.Lock()
			defer a.gate.Unlock()
			a.pending[id(66)] = pendingSave{scope: scope{Page: page}}
		}},
		{name: "a topic with a page of its own", make: func(t *testing.T, a *agentSpace, page string) {
			must(t, a.owner.Store.NoteTopicPage(t.Context(), id(67)))
			must(t, a.owner.Create(t.Context(), id(67), a.local, object{"html": "", "blocks": object{}, "meta": object{"title": "Launch", "pageType": "blocks", "topicOf": object{"page": page, "code": "T-1234"}}}))
		}},
	}
}

// Nobody used the first pages, so they go with their agents. Each of the others has
// one thing more, and stays, also when no serve runs.
func TestThePageOfAGoneAgentStaysWithAnythingOnIt(t *testing.T) {
	withPageStore(t)
	f := start(t)
	a := agentsBeside(t, f)
	f.register(t, 4)
	must(t, f.allowGuests(t.Context()))
	must(t, f.owner.Create(t.Context(), id(1), f.local, object{"html": "", "meta": object{"title": "Plan", "pageType": "blocks"}, "blocks": object{}}))
	const first, untouched, renamed, unlocked, opened = 4000, 3000, 3001, 3002, 3003
	kinds := keptKinds()
	rows := []object{saved(81, "builder"), saved(untouched, "one"), saved(renamed, "two"), saved(unlocked, "three"), saved(opened, "four")}
	for n := range kinds {
		rows = append(rows, saved(first+n, fmt.Sprint("agent ", n)))
	}
	a.list(t, rows...)
	if made := rowsOf(t, a.sync(t), "created"); len(made) != len(rows) {
		t.Fatal(made)
	}
	rows[2]["name"] = "second"
	a.list(t, rows...)
	if out := a.sync(t); !slices.Equal(rowsOf(t, out, "renamed"), []string{a.pageOf(renamed)}) {
		t.Fatal(out)
	}
	a.lock(t, a.pageOf(unlocked), true)
	a.tab(t, a.pageOf(opened))
	for n, kind := range kinds {
		t.Log(kind.name)
		kind.make(t, a, a.pageOf(first+n))
	}
	a.list(t, rows[0])
	gone := []string{a.pageOf(untouched), a.pageOf(renamed), a.pageOf(unlocked), a.pageOf(opened)}
	check := func(want []string, live bool) {
		t.Helper()
		out := a.sync(t)
		got := rowsOf(t, out, "archived")
		for _, id := range want {
			if !slices.Contains(got, id) {
				t.Error("an empty page stays", id)
			}
		}
		for n, kind := range kinds {
			if id := a.pageOf(first + n); (live || !kind.live) && slices.Contains(got, id) {
				t.Errorf("%s did not keep its page", kind.name)
			}
		}
		if len(got) != len(want) || len(out["skipped"].([]object)) > 0 {
			t.Error(out)
		}
	}
	check(gone, true)
	check(nil, true)
	f.Stop()
	<-f.done
	var forgotten []string
	for n, kind := range kinds {
		if kind.live {
			forgotten = append(forgotten, a.pageOf(first+n))
		}
	}
	check(forgotten, false)
}

func TestTheEmptyPageOfAGoneAgentGoesAndComesBack(t *testing.T) {
	f := start(t)
	a := agentsBeside(t, f)
	builder, loose := saved(81, "builder"), saved(82, "loose")
	a.list(t, builder, loose)
	a.sync(t)
	page := a.pageOf(82)
	is := func(want bool, out object, group string, pages ...string) {
		t.Helper()
		if got := rowsOf(t, out, group); !slices.Equal(got, pages) || a.archived(t)[page] != want {
			t.Fatal(out)
		}
		if len(pages) == 0 && (out["archived"] != nil || out["restored"] != nil) {
			t.Fatal(out)
		}
	}
	before := wire(t, f.read(t, page).Content)
	a.list(t, builder)
	is(true, a.sync(t), "archived", page)
	is(true, a.sync(t), "archived")

	// The same agent finds its page, and a second round is no different.
	a.list(t, builder, loose)
	out := a.sync(t)
	is(false, out, "restored", page)
	if len(rowsOf(t, out, "created")) != 0 || len(rowsOf(t, out, "skipped")) != 0 || len(a.archived(t)) != 2 {
		t.Fatal(out)
	}
	is(false, a.sync(t), "restored")
	a.list(t, builder)
	is(true, a.sync(t), "archived", page)

	// Another agent of that name has a page of its own.
	a.list(t, builder, saved(91, "loose"))
	out = a.sync(t)
	is(true, out, "created", a.pageOf(91))
	if after := wire(t, f.read(t, page).Content); string(after) != string(before) {
		t.Fatal(string(after))
	}

	// A person brings it back, and it stays without its agent.
	f.managePage(t, page, "page.unarchive", object{"pageId": page})
	is(false, a.sync(t), "archived")
	is(false, a.sync(t), "archived")
}

// The agent has another name when it comes back. One run brings its page back
// and does what any run does for a renamed agent.
func TestAPageComesBackUnderTheNewName(t *testing.T) {
	f := start(t)
	a := agentsBeside(t, f)
	const plain, titled, broken = 82, 84, 85
	builder := saved(81, "builder")
	named := func(name string) []object {
		return []object{builder, saved(plain, name), saved(titled, name), saved(broken, name)}
	}
	a.list(t, named("old")...)
	a.sync(t)
	// The sync itself archives no page with a title of a person.
	a.change(t, a.pageOf(titled), f.local, "title", "page.title", object{"title": "Mine"})
	f.managePage(t, a.pageOf(titled), "page.archive", object{"pageId": a.pageOf(titled)})
	a.raw(t, "space.db", "INSERT INTO agent_pages VALUES(?,'archived')", a.pageOf(titled))
	a.list(t, builder)
	if out := a.sync(t); len(rowsOf(t, out, "archived")) != 2 {
		t.Fatal(out)
	}

	// Nothing can be written to one of them.
	abort := " WHEN NEW.page='" + a.pageOf(broken) + "' BEGIN SELECT RAISE(ABORT,'broken'); END"
	a.raw(t, "space.db", "CREATE TRIGGER broken BEFORE INSERT ON receipts"+abort)
	if a.owner.Pages != nil {
		a.raw(t, pagestore.DatabaseName, "CREATE TRIGGER broken BEFORE INSERT ON changes"+abort)
	}
	a.list(t, named("new")...)
	out := a.sync(t)
	is := func(n int, title, name string) {
		t.Helper()
		v := f.read(t, a.pageOf(n))
		meta := v.Content["meta"].(object)
		if meta["title"] != title || boundAgent(v) != (savedAgent{id(n), name}) || v.Archived() {
			t.Error(n, v.Archived(), string(wire(t, meta)))
		}
	}
	is(plain, "new", "new")
	is(titled, "Mine", "new")
	is(broken, "old", "old")
	if got := rowsOf(t, out, "restored"); len(got) != 3 {
		t.Error(out)
	}
	retitled := map[string]any{}
	for _, row := range out["renamed"].([]object) {
		if row["name"] != "new" || row["previous"] != "old" {
			t.Error(row)
		}
		retitled[str(row["pageId"])] = row["retitled"]
	}
	if len(retitled) != 2 || retitled[a.pageOf(plain)] != true || retitled[a.pageOf(titled)] != false {
		t.Error(out)
	}
	skipped := out["skipped"].([]object)
	if len(skipped) != 1 || skipped[0]["pageId"] != a.pageOf(broken) || skipped[0]["reason"] != "failed" || skipped[0]["error"] == nil || !syncFailed(out) {
		t.Error(out)
	}
	if len(out["created"].([]object)) != 0 {
		t.Error(out)
	}

	// The next run renames what this one could not.
	a.raw(t, "space.db", "DROP TRIGGER broken")
	if a.owner.Pages != nil {
		a.raw(t, pagestore.DatabaseName, "DROP TRIGGER broken")
	}
	if out = a.sync(t); !slices.Equal(rowsOf(t, out, "renamed"), []string{a.pageOf(broken)}) || out["restored"] != nil {
		t.Error(out)
	}
	is(broken, "new", "new")

	// Both are as empty as before.
	a.list(t, builder)
	if out = a.sync(t); len(rowsOf(t, out, "archived")) != 2 || len(out["skipped"].([]object)) != 0 {
		t.Fatal(out)
	}
	if now := a.archived(t); !now[a.pageOf(plain)] || now[a.pageOf(titled)] || !now[a.pageOf(broken)] {
		t.Fatal(now)
	}
}

func TestWhatAPersonArchivedStaysArchived(t *testing.T) {
	f := start(t)
	a := agentsBeside(t, f)
	builder, loose, bound := saved(81, "builder"), saved(82, "loose"), saved(84, "bound")
	a.list(t, builder, loose, bound)
	a.sync(t)
	page := a.pageOf(82)
	f.managePage(t, page, "page.archive", object{"pageId": page})
	stays := func() {
		t.Helper()
		if out := a.sync(t); !a.archived(t)[page] || out["restored"] != nil || out["archived"] != nil {
			t.Fatal(out)
		}
	}
	_, _, err := Manage(t.Context(), f.root, f.exe, Management{Page: page, ID: pagemodel.NewGeneratedID(), Operation: "agent.restore", Payload: encode(wire(t, object{"id": id(82)}))})
	if !errors.Is(err, spacestore.ErrAgentPageKept) {
		t.Fatal(err)
	}
	a.list(t, builder, bound)
	stays()
	a.list(t, builder, loose, bound)
	stays()
	if out := a.sync(t); len(out["skipped"].([]object)) != 1 || out["skipped"].([]object)[0]["reason"] != "archived" {
		t.Fatal(out)
	}

	// Also one that the sync had archived before, and that a person brought back
	// and archived again.
	other := a.pageOf(84)
	a.list(t, builder, loose)
	if out := a.sync(t); !slices.Equal(rowsOf(t, out, "archived"), []string{other}) {
		t.Fatal(out)
	}
	f.managePage(t, other, "page.unarchive", object{"pageId": other})
	f.managePage(t, other, "page.archive", object{"pageId": other})
	a.list(t, builder, loose, bound)
	if out := a.sync(t); !a.archived(t)[other] || out["restored"] != nil {
		t.Fatal(out)
	}

	// One from before there were marks: the signed log knows it.
	f.managePage(t, page, "page.unarchive", object{"pageId": page})
	a.raw(t, "space.db", "DROP TABLE agent_pages")
	a.list(t, builder)
	if out := a.sync(t); a.archived(t)[page] || out["archived"] != nil {
		t.Fatal(out)
	}
}

// A person gave the agent another page while its own was archived.
func TestAnArchivedPageStaysBesideAnotherOfItsAgent(t *testing.T) {
	f := start(t)
	a := agentsBeside(t, f)
	a.list(t, saved(81, "builder"), saved(82, "loose"))
	a.sync(t)
	a.list(t, saved(81, "builder"))
	a.sync(t)
	f.create(t)
	a.change(t, id(1), f.local, "workfields", "page.set", object{"agent": object{"id": id(82), "name": "loose"}})
	a.list(t, saved(81, "builder"), saved(82, "loose"))
	if out := a.sync(t); !a.archived(t)[a.pageOf(82)] || out["restored"] != nil {
		t.Fatal(out)
	}
	payload := encode(wire(t, object{"id": id(82)}))
	_, _, err := Manage(t.Context(), f.root, f.exe, Management{Page: a.pageOf(82), ID: pagemodel.NewGeneratedID(), Operation: "agent.restore", Payload: payload})
	if !errors.Is(err, spacestore.ErrAgentPageKept) {
		t.Fatal(err)
	}
}

// The sync has read the pages and waits for Core when somebody writes.
func TestAWriteBeforeTheArchiveKeepsThePage(t *testing.T) {
	f := start(t)
	a := agentsBeside(t, f)
	must(t, f.owner.Create(t.Context(), id(1), f.local, object{"html": "plan", "meta": object{"title": "Plan", "team": "tmt-gui"}}))
	a.list(t, saved(81, "builder"), saved(82, "loose"), saved(84, "other"))
	a.sync(t)
	written, unwritten := a.pageOf(82), a.pageOf(84)
	a.list(t, saved(81, "builder"), saved(85, "new")) // a new page has the rooms read
	must(t, os.WriteFile(a.dir+"/slow", nil, 0600))
	done := make(chan object, 1)
	var failed error
	time.AfterFunc(0, func() {
		out, err := SyncAgents(t.Context(), a.root, a.fixture.exe, a.dir+"/core")
		failed = err
		done <- out
	})
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(a.dir + "/asked"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the rooms were not read")
		}
		time.Sleep(5 * time.Millisecond)
	}
	a.change(t, written, f.local, "blocks", "block.batch", oneBlock("paragraph"))
	must(t, os.WriteFile(a.dir+"/go", nil, 0600))
	out := <-done
	must(t, failed)
	if !slices.Equal(rowsOf(t, out, "archived"), []string{unwritten}) || len(out["created"].([]object)) != 1 || len(out["skipped"].([]object)) != 0 {
		t.Fatal(out)
	}
	if now := a.archived(t); now[written] || !now[unwritten] {
		t.Fatal(now)
	}
}

func TestNoPageGoesWithoutACompleteList(t *testing.T) {
	f := start(t)
	a := agentsBeside(t, f)
	builder, loose := saved(81, "builder"), saved(82, "loose")
	a.list(t, builder, loose)
	a.sync(t)
	page := a.pageOf(82)
	good := wire(t, object{"identities": []object{builder}})
	for name, answer := range map[string]struct {
		list  []byte
		code  string
		fails bool
	}{
		"failed":                {good, "1", true},
		"cut off":               {good[:len(good)-3], "0", true},
		"nothing":               {nil, "0", true},
		"no rows":               {[]byte(`{}`), "0", true},
		"a row without ID":      {wire(t, object{"identities": []object{builder, {"name": "x", "lifetime": "saved"}}}), "0", true},
		"too large":             {append(slices.Clone(good), slices.Repeat([]byte(" "), 5<<20)...), "0", true},
		"twice, also temporary": {wire(t, object{"identities": []object{builder, {"id": id(81), "name": "builder", "lifetime": "temporary"}}}), "0", true},
		"twice, also retired":   {wire(t, object{"identities": []object{{"id": id(81), "name": "builder", "lifetime": "saved", "retired": true}, builder}}), "0", true},
		"the person twice":      {wire(t, object{"identities": []object{builder, saved(83, "person"), saved(83, "person")}}), "0", true},
		"empty":                 {wire(t, object{"identities": []object{}}), "0", false},
		"no saved agent":        {wire(t, object{"identities": []object{saved(83, "person"), {"id": id(90), "name": "t", "lifetime": "temporary"}}}), "0", false},
		"now temporary":         {wire(t, object{"identities": []object{builder, {"id": id(82), "name": "loose", "lifetime": "temporary"}}}), "0", false},
		"now retired":           {wire(t, object{"identities": []object{builder, {"id": id(82), "name": "loose", "lifetime": "saved", "retired": true}}}), "0", false},
	} {
		must(t, os.WriteFile(a.dir+"/list", answer.list, 0600))
		must(t, os.WriteFile(a.dir+"/code", []byte(answer.code), 0600))
		out, err := SyncAgents(t.Context(), a.root, a.fixture.exe, a.dir+"/core")
		if (err != nil) != answer.fails || out["archived"] != nil || a.archived(t)[page] {
			t.Error(name, out, err)
		}
	}
	// The person's own page, from when they were an agent.
	person := a.pageOf(83)
	must(t, f.owner.Create(t.Context(), person, f.local, pageContent(83, "person")))
	must(t, os.WriteFile(a.dir+"/code", []byte("0"), 0600))
	a.list(t, builder, loose, saved(83, "person"))
	if out := a.sync(t); out["archived"] != nil || a.archived(t)[person] {
		t.Fatal(out)
	}
}

func pageContent(n int, name string) object { return page.AgentContent(id(n), name) }

// Only the page whose ID comes from its agent is the sync's own.
func TestAPageThatAPersonBoundStays(t *testing.T) {
	f := start(t)
	a := agentsBeside(t, f)
	must(t, f.owner.Create(t.Context(), id(1), f.local, pageContent(82, "loose")))
	a.list(t, saved(81, "builder"))
	if out := a.sync(t); out["archived"] != nil || len(out["skipped"].([]object)) != 0 || a.archived(t)[id(1)] {
		t.Fatal(out)
	}
	for _, m := range []Management{
		{Page: id(1), Payload: encode(wire(t, object{"id": id(82)}))},
		{Page: a.pageOf(81), Payload: encode(wire(t, object{"id": id(81), "name": "builder"}))},
		{Page: a.pageOf(81), Payload: encode(wire(t, object{"id": id(82)}))},
	} {
		m.ID, m.Operation = pagemodel.NewGeneratedID(), "agent.archive"
		if _, _, err := Manage(t.Context(), f.root, f.exe, m); !errors.Is(err, spacestore.ErrInvalid) {
			t.Error(m.Page, err)
		}
	}
}

// What the serve cannot look into may hold something of any page.
func TestAnUnknownStoreKeepsEveryPage(t *testing.T) {
	for name, spoil := range map[string]func(*testing.T, *agentSpace){
		"a table of a later release": func(t *testing.T, a *agentSpace) {
			a.raw(t, "space.db", "CREATE TABLE later(x); INSERT INTO later VALUES(1)")
		},
		"a page store that is off": func(t *testing.T, a *agentSpace) {
			must(t, os.WriteFile(filepath.Join(a.root, "colab", pagestore.DatabaseName), nil, 0600))
		},
		"boards that do not open": func(_ *testing.T, a *agentSpace) {
			a.boards.mu.Lock()
			defer a.boards.mu.Unlock()
			a.boards.failed = errors.New("damaged")
		},
		"boards that nobody opened": func(t *testing.T, a *agentSpace) {
			must(t, os.WriteFile(filepath.Join(a.root, "colab", pagestore.BoardsName), nil, 0600))
		},
		"a staged file that cannot be read": func(t *testing.T, a *agentSpace) {
			must(t, os.MkdirAll(filepath.Join(a.root, "colab", "attach-slots", strings.Repeat("a", 32)), 0700))
		},
		"a list of shares that cannot be read": func(t *testing.T, a *agentSpace) {
			_, err := shares.Change(t.Context(), a.root, func(w *shares.Workspaces) error { w.Default = "home"; return nil })
			must(t, err)
			must(t, os.WriteFile(filepath.Join(a.root, "colab", "shares.json"), []byte("{"), 0600))
		},
		"a file that is just staged": func(t *testing.T, a *agentSpace) {
			must(t, os.MkdirAll(filepath.Join(a.root, "colab", "attach-slots", ".stage-1"), 0700))
		},
	} {
		t.Run(name, func(t *testing.T) {
			if name == "a page store that is off" {
				was := pageowner.ForTests
				pageowner.ForTests = nil
				t.Cleanup(func() { pageowner.ForTests = was })
			}
			a := agentsBeside(t, start(t))
			a.list(t, saved(81, "builder"), saved(82, "loose"))
			a.sync(t)
			spoil(t, a)
			a.list(t, saved(81, "builder"))
			if out := a.sync(t); a.archived(t)[a.pageOf(82)] || out["archived"] != nil || len(out["skipped"].([]object)) != 0 {
				t.Fatal(out)
			}
		})
	}
}

// One page that cannot be archived does not stop the next.
func TestAFailureKeepsOnlyItsOwnPage(t *testing.T) {
	f := start(t)
	a := agentsBeside(t, f)
	a.list(t, saved(81, "builder"), saved(82, "loose"), saved(84, "other"))
	a.sync(t)
	a.raw(t, "space.db", "CREATE TRIGGER broken BEFORE INSERT ON agent_pages WHEN NEW.page='"+a.pageOf(82)+"' BEGIN SELECT RAISE(ABORT,'broken'); END")
	a.list(t, saved(81, "builder"))
	out := a.sync(t)
	skipped := out["skipped"].([]object)
	if !slices.Equal(rowsOf(t, out, "archived"), []string{a.pageOf(84)}) || len(skipped) != 1 || skipped[0]["pageId"] != a.pageOf(82) || skipped[0]["reason"] != "failed" || !syncFailed(out) {
		t.Fatal(out)
	}
	if now := a.archived(t); now[a.pageOf(82)] || !now[a.pageOf(84)] {
		t.Fatal("the statement stands without its mark", now)
	}
	a.raw(t, "space.db", "DROP TRIGGER broken")
	if out = a.sync(t); !slices.Equal(rowsOf(t, out, "archived"), []string{a.pageOf(82)}) {
		t.Fatal(out)
	}
}

// Only what the sync did has a mark, so the archive of any other page writes
// what it wrote before there were marks.
func TestAnOrdinaryPageLeavesNoMark(t *testing.T) {
	f := start(t)
	f.create(t)
	db := f.database(t)
	count := func(query string) (n int) {
		t.Helper()
		must(t, db.QueryRowContext(t.Context(), query).Scan(&n))
		return n
	}
	round := func() {
		t.Helper()
		for _, operation := range []string{"page.archive", "page.unarchive"} {
			f.manage(t, operation, object{"pageId": id(1)})
			if archived := f.read(t, id(1)).Archived(); archived != (operation == "page.archive") {
				t.Fatal(operation, archived)
			}
		}
	}
	round()
	if n := count("SELECT count(*) FROM agent_pages"); n != 0 {
		t.Fatal("marks", n)
	}
	_, err := db.ExecContext(t.Context(), "DROP TABLE agent_pages")
	must(t, err)
	round()
	if n := count("SELECT count(*) FROM sqlite_schema WHERE name='agent_pages'"); n != 0 {
		t.Fatal("an ordinary page made the table")
	}
}

// What a person did counts with no mark at all, and also when the table is
// missing for all of it.
func TestWhatAPersonDidCountsWithoutTheTable(t *testing.T) {
	f := start(t)
	a := agentsBeside(t, f)
	builder, archived, back := saved(81, "builder"), saved(82, "archived"), saved(84, "back")
	a.list(t, builder, archived, back)
	a.sync(t)
	a.raw(t, "space.db", "DROP TABLE agent_pages")
	for _, page := range []string{a.pageOf(82), a.pageOf(84)} {
		f.managePage(t, page, "page.archive", object{"pageId": page})
	}
	f.managePage(t, a.pageOf(84), "page.unarchive", object{"pageId": a.pageOf(84)})
	for _, rows := range [][]object{{builder}, {builder, archived, back}, {builder}} {
		a.list(t, rows...)
		out := a.sync(t)
		if now := a.archived(t); !now[a.pageOf(82)] || now[a.pageOf(84)] || out["archived"] != nil || out["restored"] != nil {
			t.Fatal(out, now)
		}
	}
}
