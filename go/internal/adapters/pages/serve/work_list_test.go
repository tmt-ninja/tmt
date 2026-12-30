package serve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pagedecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
)

const dayMs = int64(24 * time.Hour / time.Millisecond)

const (
	openTask = `<input type="checkbox">`
	doneTask = `<input type="checkbox" checked>`
	pullTask = `<a href="https://github.com/example/project/pull/7">Change</a>`
)

// listedWork is what the owner's list says of a page's work.
type listedWork struct {
	Status  string
	Release string
	Done    int64 `json:"doneAtMs"`
	Blocked int64 `json:"blockedSinceMs"`
	Work    *struct {
		Stage       string
		Done, Total int
	}
	Todos []struct {
		ID      string
		Checked bool
		Done    int64 `json:"doneAtMs"`
	}
}

func (l ownerList) work(t *testing.T, page string) listedWork {
	t.Helper()
	var out listedWork
	must(t, json.Unmarshal([]byte(l.field(page, "summary")), &out))
	return out
}

func (w listedWork) todo(id string) (at int64) {
	for _, todo := range w.Todos {
		if todo.ID == id {
			at = todo.Done
		}
	}
	return at
}

func (f *fixture) htmlPage(t *testing.T, page, source string, meta object) {
	t.Helper()
	f.writer.Lock()
	defer f.writer.Unlock()
	meta["title"] = "Page"
	must(t, f.owner.Create(t.Context(), page, f.local, object{"html": source, "meta": meta}))
}

func (f *fixture) lastActivity(t *testing.T, page string, at any) {
	t.Helper()
	f.sql(t, "UPDATE pages SET last_update_at_ms=? WHERE page=?", at, page)
}

func (f *fixture) keeps(t *testing.T, page, state string, age time.Duration, pulls ...any) {
	t.Helper()
	must(t, f.owner.Store.RememberWorkStatus(t.Context(), page, f.catalogRows(t)[page].Fingerprint,
		object{"pageId": page, "state": state, "asOfMs": time.Now().Add(-age).UnixMilli() - 1, "pulls": pulls}))
}

// keepsAge makes a kept status older and leaves the revision that it is of.
func (f *fixture) keepsAge(t *testing.T, page string, age time.Duration) {
	t.Helper()
	f.sql(t, "UPDATE work_status_cache SET value=json_set(value,'$.asOfMs',?) WHERE page=?", time.Now().Add(-age).UnixMilli(), page)
}

// times are the rows of work_observed, by item and kind.
func (f *fixture) times(t *testing.T) map[string]int64 {
	t.Helper()
	rows, err := f.database(t).QueryContext(t.Context(), "SELECT item||' '||kind,at_ms FROM work_observed")
	must(t, err)
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var item string
		var at int64
		must(t, rows.Scan(&item, &at))
		out[item] = at
	}
	must(t, rows.Err())
	return out
}

func (f *fixture) setsField(t *testing.T, on string, fields object) {
	t.Helper()
	exe, err := os.Executable()
	must(t, err)
	_, err = Edit(t.Context(), f.root, exe, on, newTestID(t), func(*page.View) (pagedecoder.ContentEdit, error) {
		return pagedecoder.ContentEdit{Structured: object{"kind": "workfields", "action": "page.set", "body": fields}}, nil
	})
	must(t, err)
}

// The two facts that status tries for a pull request, and the two for an owner,
// decide the same as every fact that there can be.
func TestTheContentDecidesOnlyWhatNoFactCanChange(t *testing.T) {
	yes, no, now, old := true, false, time.Now().UnixMilli(), uint64(1)
	pulls := []*pullObservation{nil, {State: "open"}, {State: "closed"}, {State: "merged"}, {State: "merged", Released: &no}, {State: "merged", Released: &yes}}
	owners := []*observation{{State: "waiting"}, {State: "idle"}, {State: "ended"}, {State: "unknown"}, {State: "working", Observed: now}, {State: "working", Observed: now, Last: &old}, {State: "working", Observed: 1}}
	answers := map[string]int{}
	for _, count := range [][2]int{{0, 0}, {0, 1}, {1, 1}} {
		for bits := range 16 {
			w := workContent{done: count[0], total: count[1], blocked: bits&1 > 0, needs: bits&2 > 0, pulls: bits&4 > 0}
			facts, all := [][]*pullObservation{nil}, []*observation{nil}
			if w.pulls {
				facts = nil
				for _, a := range pulls {
					facts = append(facts, []*pullObservation{a})
					for _, b := range pulls {
						facts = append(facts, []*pullObservation{a, b})
					}
				}
			}
			if bits&8 > 0 {
				w.owner, all = "someone", owners
			}
			want := ""
			for _, pull := range facts {
				for _, owner := range all {
					state := workState(w.done, w.total, w.blocked, w.needs, pull, owner)
					if want != "" && want != state {
						want = unchecked
						break
					}
					want = state
				}
				if want == unchecked {
					break
				}
			}
			if got := w.status(nil); got != want {
				t.Errorf("%+v: %s, want %s", w, got, want)
			}
			answers[want]++
		}
	}
	for _, state := range []string{"done", "blocked", "needs-you", "discussing", unchecked} {
		if answers[state] == 0 {
			t.Errorf("no case is %s: %v", state, answers)
		}
	}
}

func TestTheListSaysEachStatus(t *testing.T) {
	f := typedFixture(t)
	owner := func(n int) object { return object{"owner": object{"name": "Agent", "id": id(n)}} }
	now := time.Now().UnixMilli()
	recent, quiet := uint64(now), uint64(now-31*60_000)
	seen := map[string]observation{
		id(81): {State: "working", Last: &recent, Observed: now},
		id(82): {State: "working", Last: &quiet, Observed: now},
		id(83): {State: "working", Last: &recent, Observed: now - 31*60_000},
		id(84): {State: "waiting", Observed: now},
		id(85): {State: "idle", Observed: now},
		id(86): {State: "unknown", Observed: now},
	}
	f.activity.mu.Lock()
	f.activity.rows = seen
	f.activity.mu.Unlock()
	want := map[string]string{}
	add := func(n int, state, source string, meta object) {
		t.Helper()
		f.htmlPage(t, id(n), source, meta)
		want[id(n)] = state
	}
	blocked := func() object { return object{"blocked": "No key"} }
	add(20, "done", doneTask, object{})
	add(21, "done", doneTask, owner(80))
	add(22, "discussing", openTask, object{})
	add(23, "blocked", openTask, blocked())
	add(24, "blocked", openTask+pullTask, blocked())
	add(25, unchecked, doneTask+pullTask, blocked())
	add(26, unchecked, openTask+pullTask, object{})
	add(27, unchecked, openTask, owner(80))
	add(28, "working", openTask, owner(81))
	add(29, "possibly-stalled", openTask, owner(82))
	add(30, "unknown", openTask, owner(83))
	add(31, "needs-you", openTask, owner(84))
	add(32, "discussing", openTask, owner(85))
	add(33, "unknown", openTask, owner(86))
	f.writes(t, id(1), object{"op": "insert", "id": id(12), "type": "question", "text": "Ready?", "props": object{"kind": "short", "state": "waiting", "description": "Decide."}})
	want[id(1)] = "needs-you"
	check := func(when string) {
		t.Helper()
		pages := []string{}
		for page := range want {
			pages = append(pages, page)
		}
		list := f.wholeList(t, pages...)
		for page, state := range want {
			if got := list.work(t, page).Status; got != state {
				t.Errorf("%s: %s is %q, want %q", when, page, got, state)
			}
		}
	}
	check("by the content")
	// What a page view kept stands before it, in every state.
	states := []string{"done", "blocked", "needs-you", "waiting-ci", "waiting-release", "working", "possibly-stalled", "discussing", "unknown"}
	content := map[string]string{}
	for i, state := range states {
		page := id(20 + i)
		content[page] = want[page]
		f.keeps(t, page, state, 0)
		want[page] = state
	}
	check("by a page view")
	for i, state := range states {
		page := id(20 + i)
		f.keeps(t, page, state, time.Minute)
		want[page] = content[page]
	}
	want[id(27)] = "discussing" // the content allows it, and the other old ones not
	check("a page view too long ago")
	for i, state := range states {
		f.keeps(t, id(20+i), state, 0)
	}
	f.sql(t, "UPDATE work_status_cache SET fingerprint='1:1:0:0'")
	check("a page view of an earlier revision")
}

// What the serve's own read of Core observed is known to the next list.
func TestTheListKnowsAnAgentThatWorkIsReadFor(t *testing.T) {
	core := filepath.Join(t.TempDir(), "core")
	must(t, os.WriteFile(core, fmt.Appendf(nil, `#!/bin/sh
case "$(cat)" in
*changes.cursor*) echo '{"cursor":1}' ;;
*) echo '{"identities":[{"id":"%s","found":true,"session":{"activity":{"state":"working","lastActivityMs":%d}}}]}' ;;
esac
`, id(81), time.Now().UnixMilli()), 0700))
	f := startWithCore(t, core)
	f.register(t, 4)
	f.htmlPage(t, id(1), "plan", object{"owner": object{"name": "Agent", "id": id(81)}})
	if got := f.wholeList(t, id(1)).work(t, id(1)).Status; got != unchecked {
		t.Fatalf("nobody asked yet: %s", got)
	}
	// Another tab's read is under way, and its tab goes away.
	f.activity.refresh.Lock()
	time.AfterFunc(100*time.Millisecond, f.activity.refresh.Unlock)
	f.request(t, "POST", "/api/work-activity", wire(t, object{"owners": []string{id(81)}}), device(t, 4), 200)
	if got := f.ownerList(t, device(t, 4)).work(t, id(1)).Status; got != "working" {
		t.Fatal(got)
	}
}

// A tab that is loaded again asks while its earlier read is still under way. Nothing asks once more
// after it, so it has to hear what the agent does now (#9811).
func TestAReadThatOverlapsAnOlderOneHearsWhatAnAgentDoesNow(t *testing.T) {
	dir := t.TempDir()
	core, state := filepath.Join(dir, "core"), filepath.Join(dir, "state")
	must(t, os.WriteFile(core, fmt.Appendf(nil, `#!/bin/sh
read -r cursor activity <'%s'
case "$(cat)" in
*changes.cursor*) echo "{\"cursor\":$cursor}" ;;
*) echo "{\"identities\":[{\"id\":\"%s\",\"found\":true,\"session\":{\"activity\":{\"state\":\"$activity\",\"lastActivityMs\":null}}}]}" ;;
esac
`, state, id(81)), 0700))
	f := startWithCore(t, core)
	f.register(t, 4)
	f.htmlPage(t, id(1), "plan", object{"owner": object{"name": "Agent", "id": id(81)}})
	f.wholeList(t, id(1))
	read := func() string {
		var got struct{ Owners map[string]observation }
		must(t, json.Unmarshal(f.request(t, "POST", "/api/work-activity", wire(t, object{"owners": []string{id(81)}}), device(t, 4), 200), &got))
		return got.Owners[id(81)].State
	}
	must(t, os.WriteFile(state, []byte("1 idle\n"), 0600))
	if got := read(); got != "idle" {
		t.Fatal(got)
	}
	must(t, os.WriteFile(state, []byte("2 working\n"), 0600))
	f.activity.refresh.Lock()
	time.AfterFunc(100*time.Millisecond, f.activity.refresh.Unlock)
	if got := read(); got != "working" {
		t.Fatalf("answered with what was known before: %s", got)
	}
}

// Tabs that open together ask Core once, and one that goes away waits no longer.
func TestOverlappingFirstReadsOfAnAgentAskCoreOnce(t *testing.T) {
	core, asked := filepath.Join(t.TempDir(), "core"), filepath.Join(t.TempDir(), "asked")
	must(t, os.WriteFile(core, fmt.Appendf(nil, `#!/bin/sh
case "$(cat)" in
*changes.cursor*) echo asked >>'%s'; echo '{"cursor":1}' ;;
*) echo '{"identities":[{"id":"%s","found":true,"session":{"activity":{"state":"working","lastActivityMs":null}}}]}' ;;
esac
`, asked, id(81)), 0700))
	f := startWithCore(t, core)
	f.register(t, 4)
	f.htmlPage(t, id(1), "plan", object{"owner": object{"name": "Agent", "id": id(81)}})
	f.wholeList(t, id(1))
	f.activity.refresh.Lock()
	gone, leave := context.WithCancel(t.Context())
	left := make(chan bool)
	go func() { left <- f.waitForActivity(gone, []string{id(81)}) }()
	leave()
	select {
	case took := <-left:
		if took {
			t.Fatal("took a lock that another caller has")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a caller that went away still waits")
	}
	var tabs sync.WaitGroup
	for range 6 {
		tabs.Go(func() {
			if f.waitForActivity(t.Context(), []string{id(81)}) {
				f.refreshActivity(t.Context(), []string{id(81)})
				f.activity.refresh.Unlock()
			}
		})
	}
	time.AfterFunc(100*time.Millisecond, f.activity.refresh.Unlock)
	tabs.Wait()
	lines, err := os.ReadFile(asked)
	must(t, err)
	if n := strings.Count(string(lines), "asked"); n != 1 || f.activity.rows[id(81)].State != "working" {
		t.Fatalf("Core was asked %d times: %+v", n, f.activity.rows)
	}
}

func TestTheListNamesTheReleaseThatAPageViewProved(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	f.htmlPage(t, id(1), doneTask+pullTask, object{})
	in := func(tag string) object {
		return object{"fact": object{"state": "merged", "released": true, "tag": tag}}
	}
	check := func(want string, age time.Duration, pulls ...any) {
		t.Helper()
		f.keeps(t, id(1), "done", age, pulls...)
		if got := f.wholeList(t, id(1)).work(t, id(1)).Release; got != want {
			t.Fatalf("%q, want %q", got, want)
		}
	}
	waits := object{"fact": object{"state": "merged", "released": false, "tag": "v9"}}
	check("v2", 0, in("v1"), in("v2"), waits, object{"fact": nil})
	check("v2", time.Hour, in("v2"))
	check("", 0, waits)
	check("", 0, in(strings.Repeat("v", 129))) // the browser refuses a list with these
	check("", 0, in("v\u0007"))
	check("v3", 0, in("v3"))
	f.sql(t, "UPDATE work_status_cache SET fingerprint='1:1:0:0'")
	if got := f.ownerList(t, device(t, 4)).work(t, id(1)); got.Release != "" {
		t.Fatalf("a release of an earlier revision: %+v", got)
	}
}

// writesSeen counts the commits of others on a connection that stays open.
func (f *fixture) writesSeen(t *testing.T) func() int {
	t.Helper()
	conn, err := f.database(t).Conn(t.Context())
	must(t, err)
	t.Cleanup(func() { conn.Close() })
	return func() (n int) {
		must(t, conn.QueryRowContext(t.Context(), "PRAGMA data_version").Scan(&n))
		return n
	}
}

// A space from before has no times. Its first list gives each finished item the
// time of its page's last activity, and the second one writes nothing.
func TestTheFirstListOfAnOldSpaceStampsTheLastActivity(t *testing.T) {
	f := typedFixture(t)
	now := time.Now().UnixMilli()
	ago := map[int]any{0: now - 200*dayMs, 1: now - 6*dayMs, 2: now - 60_000, 3: nil, 4: now + dayMs}
	var pages []string
	for n := range 5 {
		f.htmlPage(t, id(20+n), doneTask, object{})
		f.htmlPage(t, id(30+n), openTask, object{"blocked": "No key"})
		f.blockPage(t, id(40+n), "To-dos")
		f.writes(t, id(40+n), object{"op": "insert", "id": id(50 + n), "type": "todo", "text": "One", "props": object{"checked": true}})
		f.writes(t, id(40+n), object{"op": "insert", "id": id(60 + n), "type": "todo", "text": "Two"})
		pages = append(pages, id(20+n), id(30+n), id(40+n))
		for _, page := range []int{20, 30, 40} {
			f.lastActivity(t, id(page+n), ago[n])
		}
	}
	if len(f.times(t)) != 0 {
		t.Fatal("the space already has times")
	}
	check := func(list ownerList, latest int64) {
		t.Helper()
		week := 0
		for n := range 5 {
			want, _ := ago[n].(int64)
			got := []int64{list.work(t, id(20+n)).Done, list.work(t, id(30+n)).Blocked, list.work(t, id(40+n)).todo(id(50 + n))}
			for i, at := range got {
				if n == 4 { // the clock went back: never later than the read
					if at < now || at > latest {
						t.Errorf("a last activity of tomorrow gives %d", at)
					}
				} else if at != want {
					t.Errorf("%d days ago, kind %d: %d, want %d", (now-want)/dayMs, i, at, want)
				}
			}
			if got[0] >= now-7*dayMs {
				week++
			}
			if at := list.work(t, id(40+n)).todo(id(60 + n)); at != 0 {
				t.Errorf("an open to-do is done at %d", at)
			}
		}
		if week != 3 {
			t.Errorf("%d pages done in 7 days", week)
		}
	}
	first := f.wholeList(t, pages...)
	latest := time.Now().UnixMilli()
	check(first, latest)
	if first.Token != f.ownerList(t, device(t, 4)).Token {
		t.Fatal("a stamp moved the list's token, so an open tab would read it again")
	}
	kept, writes := f.times(t), f.writesSeen(t)
	if len(kept) != 12 {
		t.Fatalf("%d times: %v", len(kept), kept)
	}
	before := writes()
	check(f.ownerList(t, device(t, 4)), latest)
	if token, err := f.owner.Store.ListToken(t.Context()); err != nil || token != first.Token {
		t.Fatal(token, err)
	}
	if after := writes(); after != before || !reflect.DeepEqual(f.times(t), kept) {
		t.Fatal("a quiet list wrote")
	}
	// Once its last activity is known, so is the time.
	f.lastActivity(t, id(23), now-dayMs)
	if got := f.ownerList(t, device(t, 4)).work(t, id(23)).Done; got != now-dayMs {
		t.Fatal(got)
	}
}

func TestATimeGoesWhenWorkOpensAgain(t *testing.T) {
	f := typedFixture(t)
	todo := func(n int, checked bool) {
		t.Helper()
		f.writes(t, id(1), object{"op": "props", "id": id(n), "set": object{"checked": checked}})
	}
	for _, n := range []int{20, 21} {
		f.writes(t, id(1), object{"op": "insert", "id": id(n), "type": "todo", "text": "Do it"})
	}
	todo(20, true)
	page, first, second := id(1)+" done", id(1)+":"+id(20)+" done", id(1)+":"+id(21)+" done"
	check := func(at int64, status string, items ...string) {
		t.Helper()
		f.lastActivity(t, id(1), at)
		list := f.wholeList(t, id(1)).work(t, id(1))
		kept := f.times(t)
		if len(kept) != len(items) || list.Status != status {
			t.Fatalf("%s %v, want %v", list.Status, kept, items)
		}
		shown := map[string]int64{page: list.Done, first: list.todo(id(20)), second: list.todo(id(21)), id(1) + " blocked": list.Blocked}
		for item, sent := range shown {
			if kept[item] != sent || (sent != 0) != slices.Contains(items, item) {
				t.Fatalf("%s: sent %d, kept %d", item, sent, kept[item])
			}
		}
	}
	check(1000, "discussing", first)
	todo(21, true)
	check(2000, "done", page, first, second)
	if kept := f.times(t); kept[first] != 1000 || kept[page] != 2000 || kept[second] != 2000 {
		t.Fatal(kept)
	}
	todo(20, false)
	check(3000, "discussing", second)
	todo(20, true)
	check(4000, "done", page, first, second)
	if kept := f.times(t); kept[first] != 4000 || kept[page] != 4000 || kept[second] != 2000 {
		t.Fatal("done again", kept)
	}
	f.writes(t, id(1), object{"op": "delete", "id": id(21)})
	check(5000, "done", page, first)
	f.writes(t, id(1), object{"op": "delete", "id": id(20)})
	check(6000, "discussing")

	f.setsField(t, id(1), object{"blocked": "No key"})
	check(7000, "blocked", id(1)+" blocked")
	f.setsField(t, id(1), object{"blocked": "No other key"})
	check(8000, "blocked", id(1)+" blocked")
	if f.times(t)[id(1)+" blocked"] != 7000 {
		t.Fatal("blocked since another time")
	}
	f.setsField(t, id(1), object{"blocked": nil})
	check(9000, "discussing")
}

func TestWhatTheListDoesNotKnowChangesNothing(t *testing.T) {
	f := typedFixture(t)
	f.htmlPage(t, id(2), doneTask+pullTask, object{})
	f.htmlPage(t, id(3), doneTask, object{})
	f.keeps(t, id(2), "done", 0)
	f.lastActivity(t, id(2), 1000)
	f.lastActivity(t, id(3), 1000)
	check := func(two, three string) {
		t.Helper()
		list, kept := f.wholeList(t, id(2), id(3)), f.times(t)
		for page, want := range map[string]string{id(2): two, id(3): three} {
			if got := list.work(t, page); got.Status != want || got.Done != 1000 || kept[page+" done"] != 1000 {
				t.Fatalf("%s: %+v %v", want, got, kept)
			}
		}
	}
	check("done", "done")
	f.keeps(t, id(2), "waiting-ci", time.Hour) // too old to end a time
	f.keeps(t, id(3), "unknown", 0)
	check("waiting-ci", "unknown")
	f.sql(t, "DELETE FROM work_status_cache WHERE page=?", id(2))
	check(unchecked, "unknown")

	// Past 64 to-dos the list cannot tell which are gone.
	ops := []any{}
	for n := range 65 {
		ops = append(ops, object{"op": "insert", "id": id(200 + n), "type": "todo", "text": "One of many"})
	}
	must(t, f.batch(t, ops))
	f.sql(t, "INSERT INTO work_observed VALUES(?,'done',5)", id(1)+":"+id(999))
	f.wholeList(t, id(1))
	if f.times(t)[id(1)+":"+id(999)+" done"] != 5 {
		t.Fatal("the time of a to-do that the list cannot see is gone")
	}
	f.writes(t, id(1), object{"op": "delete", "id": id(200)})
	f.wholeList(t, id(1))
	if len(f.times(t)) != 2 {
		t.Fatal("the time of a to-do that is gone stays", f.times(t))
	}
}

// After a minute the last page view still says what a page is, as long as the
// page's present content allows it. It ends no time, and begins one only when it
// saw this same revision.
func TestAnOldPageViewStandsWhereTheContentAllowsIt(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	old := 10 * time.Minute
	agent := func() object { return object{"owner": object{"name": "Agent", "id": id(80)}} }
	source := func(on, source string) {
		t.Helper()
		_, err := Edit(t.Context(), f.root, f.Server.exe, on, newTestID(t), func(*page.View) (pagedecoder.ContentEdit, error) {
			return pagedecoder.ContentEdit{Source: source}, nil
		})
		must(t, err)
	}
	working, reopened, finished, edited, never, waits, asks := id(20), id(21), id(22), id(23), id(24), id(25), id(26)
	f.htmlPage(t, working, openTask, agent())
	f.htmlPage(t, asks, openTask, agent())
	f.htmlPage(t, never, openTask+pullTask, object{})
	for _, page := range []string{reopened, finished, edited, waits} {
		f.htmlPage(t, page, doneTask+pullTask, object{})
	}
	pages := []string{working, reopened, finished, edited, never, waits, asks}
	for _, page := range pages {
		f.lastActivity(t, page, 1000)
	}
	f.keeps(t, working, "working", old)
	f.keeps(t, asks, "needs-you", old)
	f.keeps(t, reopened, "done", 0)
	f.keeps(t, finished, "done", old)
	f.keeps(t, edited, "done", old)
	f.keeps(t, waits, "unknown", old)
	source(edited, doneTask+pullTask+"<p>More</p>")
	f.lastActivity(t, edited, 2000)
	f.inProjects(t, finished, "launch")
	must(t, f.owner.Store.SaveProjectOrder(t.Context(), "launch", 0, []string{finished}))
	check := func(want map[string]string, times map[string]int64) ownerList {
		t.Helper()
		list := f.wholeList(t, pages...)
		for page, status := range want {
			if got := list.work(t, page); got.Status != status || got.Done != times[page+" done"] {
				t.Errorf("%s: %+v, want %s", page, got, status)
			}
		}
		if got := f.times(t); !reflect.DeepEqual(got, times) {
			t.Errorf("times %v, want %v", got, times)
		}
		return list
	}
	want := map[string]string{working: "working", reopened: "done", finished: "done", edited: "done", never: unchecked, waits: unchecked, asks: "needs-you"}
	list := check(want, map[string]int64{reopened + " done": 1000, finished + " done": 1000})
	// An order goes by the last minute and the content, so the page is still in it.
	if got := list.Orders["launch"].Items; !slices.Equal(got, []string{finished}) {
		t.Errorf("the order has %v", got)
	}
	f.keeps(t, finished, "done", 0)
	if got := f.wholeList(t, pages...).Orders["launch"].Items; len(got) != 0 {
		t.Errorf("the order has %v", got)
	}

	source(reopened, openTask+pullTask)
	f.lastActivity(t, reopened, 3000)
	f.keepsAge(t, reopened, old)
	want[reopened] = unchecked
	check(want, map[string]int64{finished + " done": 1000})

	// What the serve has observed of the agent stands before an old page view.
	f.activity.mu.Lock()
	f.activity.rows = map[string]observation{id(80): {State: "idle", Observed: time.Now().UnixMilli()}}
	f.activity.mu.Unlock()
	want[working], want[asks] = "discussing", "discussing"
	check(want, map[string]int64{finished + " done": 1000})
}

func TestAListDuringAWriteStampsInTheNextOne(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	f.htmlPage(t, id(1), doneTask, object{})
	f.lastActivity(t, id(1), 1000)
	f.keeps(t, id(1), "unknown", 0) // so that nothing is stamped yet
	f.wholeList(t, id(1))
	f.sql(t, "DELETE FROM work_status_cache")
	check := func(when string, kept int) {
		t.Helper()
		began := time.Now()
		if got := f.ownerList(t, device(t, 4)).work(t, id(1)); got.Status != "done" || got.Done != 1000 {
			t.Fatalf("%s: %+v", when, got)
		}
		if took := time.Since(began); took > pagedecoder.RaceScale*2*time.Second {
			t.Fatalf("%s: the list waited %v", when, took)
		}
		if got := len(f.times(t)); got != kept {
			t.Fatalf("%s: %d times", when, got)
		}
	}
	f.writer.Lock()
	check("during a save", 0)
	f.writer.Unlock()

	conn, err := f.database(t).Conn(t.Context())
	must(t, err)
	defer conn.Close()
	_, err = conn.ExecContext(t.Context(), "BEGIN IMMEDIATE")
	must(t, err)
	check("while another program writes", 0)
	_, err = conn.ExecContext(t.Context(), "ROLLBACK")
	must(t, err)

	f.sql(t, "CREATE TRIGGER no_times BEFORE INSERT ON work_observed BEGIN SELECT RAISE(ABORT,'disk full'); END")
	check("when the write fails", 0)
	f.sql(t, "DROP TRIGGER no_times")
	check("the next one", 1)
}

func TestListsAtOnceStampOnce(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	want := map[string]int64{}
	for n := range 10 {
		f.htmlPage(t, id(20+n), doneTask, object{})
		f.lastActivity(t, id(20+n), 1000+n)
		want[id(20+n)+" done"] = int64(1000 + n)
	}
	var all sync.WaitGroup
	for range 8 {
		all.Go(func() {
			for range 5 {
				list, err := f.listed(t.Context(), "")
				if err != nil {
					t.Error(err)
					return
				}
				for _, row := range list.Pages {
					var got listedWork
					if len(row.Summary) == 0 {
						continue // another list was reading it
					}
					if err := json.Unmarshal(row.Summary, &got); err != nil || got.Done != want[row.ID+" done"] {
						t.Errorf("%+v %v", got, err)
					}
				}
			}
		})
	}
	all.Wait()
	f.wholeList(t, id(20), id(29))
	f.ownerList(t, device(t, 4))
	if got := f.times(t); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}

func TestTheTimesGoWithADeletedPage(t *testing.T) {
	f := typedFixture(t)
	for _, on := range []string{id(1), id(2)} {
		if on != id(1) {
			f.blockPage(t, on, "Other")
		}
		f.writes(t, on, object{"op": "insert", "id": id(20), "type": "todo", "text": "Do it", "props": object{"checked": true}})
		f.setsField(t, on, object{"blocked": "No key"})
	}
	old := f.wholeList(t, id(1), id(2))
	if len(f.times(t)) != 6 {
		t.Fatal(f.times(t))
	}
	f.managePage(t, id(1), "page.delete", object{"pageId": id(1)})
	left := f.times(t)
	for item := range left {
		if !strings.HasPrefix(item, id(2)) {
			t.Fatal(left)
		}
	}
	if len(left) != 3 {
		t.Fatal(left)
	}
	// A list that was read before the page went brings nothing back.
	err := f.owner.Store.StampWork(t.Context(), old.Token, spacestore.WorkTimes{{Item: id(1), Kind: "done"}: 1}, []spacestore.WorkMark{{Item: id(2), Kind: "done"}})
	if err != spacestore.ErrConflict || len(f.times(t)) != 3 {
		t.Fatal(err, f.times(t))
	}
}

// The list counts a sub-page by its manual state, unless a page view kept a
// status that is known. What the content alone says does not count.
func TestTheListCountsSubPagesByTheirManualState(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	children := []any{}
	add := func(n int, source, state string) string {
		t.Helper()
		f.htmlPage(t, id(n), source, object{"pageState": state})
		children = append(children, id(n))
		return id(n)
	}
	add(20, doneTask, "todo")                  // as marked, whatever its to-dos say
	add(21, openTask, "done")                  // as marked
	add(22, openTask+pullTask, "done")         // as marked
	add(23, openTask+pullTask, "todo")         // as marked
	kept := add(24, openTask+pullTask, "todo") // done by a page view
	unknown := add(25, openTask, "done")       // unknown to a page view: as marked
	old := add(26, openTask+pullTask, "todo")  // done by a page view too long ago: as marked
	f.htmlPage(t, id(1), "parent", object{"work": object{"version": json.Number("2"), "order": children}})
	f.keeps(t, kept, "done", 0)
	f.keeps(t, unknown, "unknown", 0)
	f.keeps(t, old, "done", time.Hour)
	list := f.wholeList(t, append([]string{id(1)}, id(20), id(21), id(22), id(23), kept, unknown, old)...)
	if got := list.work(t, id(1)).Work; got == nil || got.Done != 4 || got.Total != 7 || got.Stage != "in-progress" {
		t.Fatalf("%+v", got)
	}
}

// The status, the release and the times are the owner's alone (#9728).
func TestOnlyTheOwnerGetsTheWorkOfTheList(t *testing.T) {
	f := hubFixture(t)
	f.writes(t, id(1), object{"op": "insert", "id": id(20), "type": "todo", "text": "Do it", "props": object{"checked": true}})
	f.setsField(t, id(1), object{"blocked": "No key"})
	f.wholeList(t, id(1))
	f.keeps(t, id(1), "waiting-release", 0, object{"fact": object{"state": "merged", "released": true, "tag": "v9.hidden"}})
	f.sql(t, "INSERT OR IGNORE INTO work_observed VALUES(?,'done',1)", id(1))
	list := f.ownerList(t, device(t, 4))
	fields := []string{"waiting-release", "v9.hidden", "doneAtMs", "blockedSinceMs"}
	paths := []string{"/api/pages", "/api/pages/with/" + id(1), "/api/pages/after/" + strings.Repeat("0", 64)}
	for _, h := range []http.Header{device(t, 4), remoteOwner(t, 5, nil)} {
		for _, path := range paths {
			raw := string(f.request(t, "GET", path, nil, h, 200))
			for _, field := range fields {
				if !strings.Contains(raw, field) {
					t.Errorf("the owner gets no %s from %s", field, path)
				}
			}
		}
	}
	none := func(who string, raw []byte) {
		t.Helper()
		for _, field := range fields {
			if strings.Contains(string(raw), field) {
				t.Errorf("%s gets %s: %s", who, field, raw)
			}
		}
	}
	var member spacestore.DeviceContext
	must(t, json.Unmarshal([]byte(device(t, 4).Get("Tmt-Device-Context")), &member))
	member.Owner = false
	for who, h := range map[string]http.Header{
		"nobody": nil, "a device that is not the owner's": contextHeader(t, member),
		"a guest":                        contextHeader(t, memberContext(guestMember, guestPhone)),
		"a member that is not confirmed": remoteOwner(t, 5, func(c *spacestore.DeviceContext) { c.Confirmed = false }),
	} {
		for _, path := range append(paths, "/api/pages/after/"+list.Token) {
			none(who, f.request(t, "GET", path, nil, h, 403))
		}
	}
	// The command's way to the list is for programs on this computer.
	for _, h := range []http.Header{device(t, 4), contextHeader(t, memberContext(guestMember, guestPhone))} {
		none("a browser", f.request(t, "POST", ListPath, []byte(`{"work":true}`), h, 403))
	}
	heard := 0
	guest := f.guestTab(t)
	guest.heard = func(raw []byte) { heard++; none("a guest's tab", raw) }
	guest.join()
	if heard == 0 {
		t.Fatal("the guest heard nothing")
	}
	reader := f.addLink(t, id(50), [32]byte{5})
	f.manage(t, "page.share", object{"pageId": id(1), "mode": "link"})
	granted := f.session(t, reader, 200)
	none("a link reader's session", wire(t, granted))
	c := f.dialReader(t, granted["token"].(string))
	must(t, c.Write(t.Context(), 1, wire(t, object{"version": 1, "space": f.Space(), "page": id(1), "epoch": granted["epoch"], "type": "hello", "device": granted["principal"], "membershipRevision": "0", "cursors": []any{}})))
	none("a link reader's page", wire(t, receive(t, c, "catchup")))
	same := func(raw []byte) ([]byte, error) { return raw, nil }
	bundle, err := f.read(t, id(1)).Export(uint64(time.Now().UnixMilli()), page.ExportAssets{RenderBlocks: same, Standalone: same})
	must(t, err)
	none("an export", fmt.Appendf(nil, "%s", bundle))
}
