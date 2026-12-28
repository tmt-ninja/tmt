package serve

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
)

// ownerList is GET /api/pages as the owner's browser gets it.
type ownerList struct {
	raw      []byte
	Token    string                             `json:"listToken"`
	Pages    []map[string]json.RawMessage       `json:"pages"`
	Prefixes map[string]projectPrefix           `json:"projectPrefixes"`
	Orders   map[string]spacestore.ProjectOrder `json:"projectOrders"`
	Omitted  []string                           `json:"projectOrdersOmitted"`
}

func (f *fixture) ownerList(t *testing.T, h http.Header) ownerList {
	t.Helper()
	var list ownerList
	list.raw = f.request(t, "GET", "/api/pages", nil, h, 200)
	must(t, json.Unmarshal(list.raw, &list))
	return list
}

// field is a page's field as it was sent, and "" for one that was not.
func (l ownerList) field(page, name string) string {
	for _, row := range l.Pages {
		if string(row["pageId"]) == `"`+page+`"` {
			return string(row[name])
		}
	}
	return "no such page"
}

// wholeList is the list once every readable page has its summary.
func (f *fixture) wholeList(t *testing.T, readable ...string) ownerList {
	t.Helper()
	return settle(func() ownerList { return f.ownerList(t, device(t, 4)) }, func(l ownerList) bool {
		return !slices.ContainsFunc(readable, func(page string) bool { return l.field(page, "summary") == "" })
	})
}

func (f *fixture) project(t *testing.T, name, action, value string) {
	t.Helper()
	must(t, f.owner.Store.SetProject(t.Context(), name, action, value))
}

func (f *fixture) inProjects(t *testing.T, page string, names ...string) {
	t.Helper()
	must(t, f.owner.Store.SetProjects(t.Context(), []spacestore.ProjectChange{{Page: page, Projects: names}}))
}

func (f *fixture) blockPage(t *testing.T, page, title string) {
	t.Helper()
	f.writer.Lock()
	defer f.writer.Unlock()
	must(t, f.owner.Create(t.Context(), page, f.local, object{"html": "", "meta": object{"title": title, "pageType": "blocks"}, "blocks": object{}}))
}

func (f *fixture) sql(t *testing.T, statement string, args ...any) {
	t.Helper()
	_, err := f.database(t).ExecContext(t.Context(), statement, args...)
	must(t, err)
}

// The list says of each prefix what a change of it would meet (#9686).
func TestTheListSaysWhichPrefixesAreFixed(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	f.register(t, 4)
	list := f.ownerList(t, device(t, 4))
	if !strings.Contains(string(list.raw), `"projectPrefixes":{},"projectOrders":{},"projectOrdersOmitted":[]`) {
		t.Fatalf("a space without projects: %s", list.raw)
	}
	f.project(t, "launch", "create", "")
	f.project(t, "notes", "create", "")
	check := func(want projectPrefix) {
		t.Helper()
		got := f.ownerList(t, device(t, 4)).Prefixes
		if got["launch"] != want || got["notes"] != (projectPrefix{"NOTES", false}) || len(got) != 2 {
			t.Fatalf("%v, want %v", got, want)
		}
		if err := f.owner.Store.SetProject(t.Context(), "launch", "prefix", "OTHER"); (err == spacestore.ErrPrefixIssued) != want.Issued {
			t.Fatalf("the list says issued %v, a change says %v", want.Issued, err)
		} else if err == nil {
			f.project(t, "launch", "prefix", want.Prefix)
		}
	}
	check(projectPrefix{"LAUNCH", false})
	f.project(t, "launch", "prefix", "GO")
	check(projectPrefix{"GO", false})
	numbered := newPageID(f.Space(), id(90))
	f.request(t, "POST", BrowserManagementPath, f.signedSpaceRequest(t, "page.new", id(90), object{"pageId": numbered, "title": "Plan", "project": "launch"}), device(t, 2), 200)
	check(projectPrefix{"GO", true})
	// The number outlives its page.
	f.request(t, "POST", BrowserManagementPath, f.signedSpaceRequest(t, "project.manage", id(91), object{"action": "create", "name": "launch"}), device(t, 2), 200)
	f.managePage(t, numbered, "page.delete", object{"pageId": numbered})
	check(projectPrefix{"GO", true})
}

func TestTheListNamesTheRepositoryOfTheFirstProjectThatHasOne(t *testing.T) {
	f := start(t)
	f.register(t, 4)
	f.create(t)
	f.blockPage(t, id(2), "Alone")
	f.inProjects(t, id(1), "alpha", "beta", "gamma")
	check := func(want string) {
		t.Helper()
		list := f.ownerList(t, device(t, 4))
		if got := list.field(id(1), "ticketRepository"); got != want {
			t.Fatalf("%s, want %s", got, want)
		}
		if got := list.field(id(2), "ticketRepository"); got != "" {
			t.Fatalf("a page without a project has %s", got)
		}
	}
	check("")
	f.project(t, "gamma", "repo", "team/gamma")
	check(`"team/gamma"`)
	f.project(t, "beta", "repo", "team/beta")
	check(`"team/beta"`)
	// The browser refuses a whole list that has one it does not know the form of.
	f.sql(t, "UPDATE project_meta SET repository='no repository' WHERE name='alpha'")
	check(`"team/beta"`)
	f.project(t, "alpha", "repo", "team/alpha")
	check(`"team/alpha"`)
	f.project(t, "alpha", "clear-repo", "")
	check(`"team/beta"`)
}

// The order in the list is the one that the order's own read shows, and the
// store keeps every item that is hidden.
func TestTheListHasTheOpenItemsOfEachOrder(t *testing.T) {
	f := typedFixture(t)
	todo := func(on string, n int, checked bool) string {
		t.Helper()
		f.writes(t, on, object{"op": "insert", "id": id(n), "type": "todo", "text": fmt.Sprint("To-do ", n), "props": object{"checked": checked}})
		return on + ":" + id(n)
	}
	open, finished, deleted, moved, broken := id(1), id(2), id(3), id(4), id(5)
	for i, page := range []string{finished, deleted, moved, broken} {
		f.blockPage(t, page, fmt.Sprint("Page ", i))
	}
	openItem, checkedItem, brokenItem := todo(open, 20, false), todo(open, 21, true), todo(broken, 22, false)
	todo(finished, 23, true)
	for _, page := range []string{open, finished, deleted, moved, broken} {
		f.inProjects(t, page, "launch")
	}
	f.inProjects(t, moved, "other")
	readable := []string{open, finished, moved, broken}
	f.wholeList(t, readable...) // gives the to-dos their numbers

	stored := []string{finished, checkedItem, broken, openItem, deleted, moved, brokenItem, open}
	must(t, f.owner.Store.SaveProjectOrder(t.Context(), "launch", 0, stored))
	f.managePage(t, deleted, "page.delete", object{"pageId": deleted})
	check := func(revision int64, want ...string) ownerList {
		t.Helper()
		list := f.wholeList(t, open, finished, moved)
		got := list.Orders["launch"]
		if got.Revision != revision || !slices.Equal(got.Items, want) || len(list.Omitted) != 0 {
			t.Fatalf("%+v %v, want %v", got, list.Omitted, want)
		}
		reply, err := f.workOrder(t.Context(), OrderRequest{Project: "launch"}, true)
		must(t, err)
		if !slices.Equal(reply.Current.Items, got.Items) || reply.Current.Revision != got.Revision {
			t.Fatalf("the list has %v, the order itself %v", got, reply.Current)
		}
		return list
	}
	list := check(1, broken, openItem, brokenItem, open)
	if other, ok := list.Orders["other"]; !ok || other.Revision != 0 || other.Items == nil || len(other.Items) != 0 {
		t.Fatalf("a project without an order: %+v", list.Orders)
	}

	// A status that a page view found stands before the content alone.
	status := func(state string) {
		t.Helper()
		must(t, f.owner.Store.RememberWorkStatus(t.Context(), open, f.catalogRows(t)[open].Fingerprint, object{"pageId": open, "state": state, "asOfMs": time.Now().UnixMilli() - 1}))
	}
	status("done")
	check(1, broken, openItem, brokenItem)
	status("working")
	check(1, broken, openItem, brokenItem, open)

	// Past 64 to-dos the list cannot tell whether one is still there.
	ops := []any{}
	for n := range 64 {
		ops = append(ops, object{"op": "insert", "id": id(200 + n), "type": "todo", "text": "One of many", "after": id(typedBlock)})
	}
	must(t, f.batch(t, ops))
	check(1, broken, brokenItem, open)

	// What cannot be read is hidden, and stays in the order.
	f.sql(t, "DELETE FROM epoch_secrets WHERE page=?", broken)
	f.activity.mu.Lock()
	delete(f.activity.pages, broken)
	f.activity.mu.Unlock()
	list = check(1, open)
	if got := list.field(broken, "stateError"); got != `"page-unavailable"` {
		t.Fatalf("the unreadable page has %s", got)
	}
	order, err := f.owner.Store.ProjectOrder(t.Context(), "launch")
	must(t, err)
	if !slices.Equal(order.Items, stored) {
		t.Fatalf("a read changed the stored order: %v", order.Items)
	}

	// A corrupt order takes only itself away.
	for _, corrupt := range []string{"no order", "null", `[1]`, `{"a":1}`, fmt.Sprintf(`["%s","%s"]`, open, open)} {
		f.sql(t, "UPDATE project_meta SET order_items=? WHERE name='launch'", corrupt)
		list = f.ownerList(t, device(t, 4))
		if _, ok := list.Orders["launch"]; ok || list.Orders["other"].Items == nil || slices.Contains(list.Omitted, "launch") || len(list.Pages) != 4 {
			t.Fatalf("%s: %+v %v", corrupt, list.Orders, list.Omitted)
		}
	}
	f.sql(t, "UPDATE project_meta SET order_items='[]',order_revision=9007199254740992 WHERE name='launch'")
	if _, ok := f.ownerList(t, device(t, 4)).Orders["launch"]; ok {
		t.Fatal("a revision that the browser cannot count with")
	}
}

// A list during a write says which pages it could not read. The next one reads them.
func TestTheListMarksAPageItCouldNotRead(t *testing.T) {
	f := typedFixture(t)
	f.blockPage(t, id(3), "Archived")
	f.managePage(t, id(3), "page.archive", object{"pageId": id(3)})
	f.writer.Lock()
	must(t, f.owner.Create(t.Context(), id(2), f.local, object{"html": "", "meta": object{"title": "Shell", "pageType": "shell", "shell": object{"version": json.Number("1"), "items": object{}, "order": []any{}}}}))
	f.writer.Unlock()
	f.inProjects(t, id(1), "launch")
	must(t, f.owner.Store.SaveProjectOrder(t.Context(), "launch", 0, []string{id(1)}))
	check := func(list ownerList, page, state, failed string) {
		t.Helper()
		if s, e := list.field(page, "state"), list.field(page, "stateError"); s != state || e != failed {
			t.Fatalf("%s: state %q, error %q", page, s, e)
		}
	}
	read := func() ownerList {
		return settle(func() ownerList { return f.ownerList(t, device(t, 4)) }, func(l ownerList) bool {
			return l.field(id(1), "summary") != "" && l.field(id(2), "title") != ""
		})
	}
	read()
	f.command(t, object{"op": "insert", "id": id(12), "type": "paragraph", "text": "More."})
	f.writer.Lock()
	during := f.ownerList(t, device(t, 4))
	f.writer.Unlock()
	check(during, id(1), "null", `"page-unavailable"`)
	if order := during.Orders["launch"]; order.Revision != 1 || order.Items == nil || len(order.Items) != 0 {
		t.Fatalf("an unread page is hidden in the order: %+v", order)
	}
	after := read()
	check(after, id(1), "", "")
	if order := after.Orders["launch"]; !slices.Equal(order.Items, []string{id(1)}) {
		t.Fatalf("a read page is in the order: %+v", order)
	}
	// Neither a shell nor an archived page is one that could not be read.
	for _, list := range []ownerList{during, after} {
		check(list, id(2), "", "")
		check(list, id(3), "", "")
		if list.field(id(2), "summary") != "" || list.field(id(3), "summary") != "" {
			t.Fatal("a page without a summary by its kind has one")
		}
	}
}

// What does not fit gives way in this order: whole orders, repositories, then
// the summary of the page that was longest unchanged.
func TestALargeListKeepsWhatItCan(t *testing.T) {
	f := typedFixture(t)
	names := []string{"alpha", "beta"}
	f.inProjects(t, id(1), names...)
	f.project(t, "alpha", "repo", "team/alpha")
	for _, name := range names {
		must(t, f.owner.Store.SaveProjectOrder(t.Context(), name, 0, []string{id(1)}))
	}
	f.wholeList(t, id(1))
	f.activity.mu.Lock()
	kept := f.activity.pages[id(1)]
	f.activity.mu.Unlock()
	// with is the list while the page's summary is that many bytes long.
	with := func(size int) ownerList {
		t.Helper()
		shown := kept
		shown.summary = json.RawMessage(`{"author":"` + strings.Repeat("a", size-len(`{"author":""}`)) + `"}`)
		f.rememberDisplay(id(1), shown)
		list := f.ownerList(t, device(t, 4))
		if len(list.raw) > listBytes {
			t.Fatalf("%d bytes", len(list.raw))
		}
		if len(list.Prefixes) != 2 {
			t.Fatal("the prefixes left", list.Prefixes)
		}
		return list
	}
	room := 1000 + listBytes - len(with(1000).raw)
	order := len(wire(t, spacestore.ProjectOrder{Revision: 1, Items: []string{id(1)}}))
	const repository = `"team/alpha"`
	for _, c := range []struct {
		size                int
		shown               []string
		repository, unready string
	}{
		{room - 4, names, repository, ""},
		{room + 4, []string{"alpha"}, repository, ""},
		{room + order + 4, nil, repository, ""},
		{room + 2*order + 8, nil, "", ""},
		{room + 2*order + 200, names, "", `"page-unavailable"`},
	} {
		list := with(c.size)
		shown := slices.Sorted(maps.Keys(list.Orders))
		left := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return slices.Contains(c.shown, n) })
		if !slices.Equal(shown, c.shown) || !slices.Equal(list.Omitted, left) {
			t.Fatalf("%d bytes over: orders %v, omitted %v", c.size-room, shown, list.Omitted)
		}
		if got := list.field(id(1), "ticketRepository"); got != c.repository {
			t.Fatalf("%d bytes over: repository %q", c.size-room, got)
		}
		if got := list.field(id(1), "stateError"); got != c.unready || (list.field(id(1), "summary") == "") != (c.unready != "") {
			t.Fatalf("%d bytes over: stateError %q", c.size-room, got)
		}
	}
}

// A catalog that just fits is sent without them, never refused because of them.
func TestTheNewFieldsNeverRefuseAList(t *testing.T) {
	list := func(bytes int) (*pageList, error) {
		c := &spacestore.Catalog{Pages: []spacestore.CatalogPage{{ID: id(1), Projects: []string{"alpha"}, State: json.RawMessage("null"), StateError: pageUnavailable}}, Projects: []string{"alpha"}}
		plain := &spacestore.Catalog{Pages: []spacestore.CatalogPage{{ID: id(1), Projects: []string{"alpha"}}}, Projects: []string{"alpha"}}
		c.Space = strings.Repeat("s", bytes-len(wire(t, plain)))
		l := newPageList(c, []spacestore.ListedProject{{Name: "alpha", Prefix: "ALPHA", Repository: "team/alpha"}})
		return l, l.fit([]int{0}, map[string]spacestore.ProjectOrder{"alpha": {Items: []string{id(1)}}})
	}
	l, err := list(listBytes)
	must(t, err)
	if raw := wire(t, l); len(raw) != listBytes || strings.Contains(string(raw), "rojectPrefixes") || strings.Contains(string(raw), "stateError") {
		t.Fatal(len(raw), string(raw[:200]))
	}
	if _, err := list(listBytes + 1); err != spacestore.ErrCapacity {
		t.Fatal(err)
	}
}

// The three ways to the list answer the owner alone, and no reader, guest or
// export is told what it has (#9686).
func TestOnlyTheOwnerGetsProjectsOrdersAndRepositories(t *testing.T) {
	f := hubFixture(t)
	f.project(t, "hidden name", "create", "")
	f.project(t, "hidden name", "prefix", "HIDDEN")
	f.project(t, "hidden name", "repo", "hidden/repository")
	f.inProjects(t, id(1), "hidden name")
	must(t, f.owner.Store.SaveProjectOrder(t.Context(), "hidden name", 0, []string{id(1)}))
	list := f.wholeList(t, id(1))
	fields := []string{"projectPrefixes", "projectOrders", "projectOrdersOmitted", "ticketRepository", "HIDDEN", "hidden/repository", "hidden name"}
	paths := []string{"/api/pages", "/api/pages/with/" + id(1), "/api/pages/after/" + strings.Repeat("0", 64)}
	remote := remoteOwner(t, 5, nil)
	for _, h := range []http.Header{device(t, 4), remote} {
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
		for _, field := range append(fields, "stateError") {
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
	none("an export", []byte(fmt.Sprintf("%s", bundle)))
}
