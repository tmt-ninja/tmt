package serve

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// The browser's project.manage follows the rules of the command line, names
// no page, and never changes a page (#9686).
func TestABrowserManagesTheSpacesProjects(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	n := 100
	send := func(payload object, want int) object {
		t.Helper()
		n++
		var got object
		must(t, json.Unmarshal(f.request(t, "POST", BrowserManagementPath, f.signedSpaceRequest(t, "project.manage", id(n), payload), device(t, 2), want), &got))
		if want == 200 && got["operationId"] != id(n) {
			t.Fatal(got)
		}
		return got
	}
	ok := func(payload object) {
		t.Helper()
		got := send(payload, 200)
		head, _ := got["membershipHead"].(object)
		if _, text := head["revision"].(string); len(got) != 2 || len(head) != 2 || !text {
			t.Fatal(got)
		}
	}
	refused := func(payload object, status int, code string) {
		t.Helper()
		if got := send(payload, status); got["code"] != code {
			t.Fatal(payload, got)
		}
	}
	projects := func() string {
		t.Helper()
		c, err := f.Catalog(t.Context())
		must(t, err)
		page := []string{}
		if len(c.Pages) == 1 {
			page = c.Pages[0].Projects
		}
		return fmt.Sprint(c.Projects, page, c.Pins.Names)
	}
	is := func(want string) {
		t.Helper()
		if got := projects(); got != want {
			t.Fatalf("projects %s, want %s", got, want)
		}
	}
	// A space with no page yet can have a project.
	ok(object{"action": "create", "name": "research"})
	ok(object{"action": "create", "name": "research"})
	is("[research] [] []")
	f.create(t)
	must(t, f.owner.Store.SetProjects(t.Context(), []colabstore.ProjectChange{{Page: id(1), Projects: []string{"research"}}}))
	ok(object{"action": "pins", "names": []any{"research"}})
	ok(object{"action": "rename", "name": "research", "to": "field work"})
	is("[field work] [field work] [field work]")
	ok(object{"action": "create", "name": "notes"})
	ok(object{"action": "rename", "name": "field work", "to": "notes"})
	is("[notes] [notes] [notes]")
	for _, bad := range []object{
		{"action": "create", "name": " bad"},
		{"action": "create", "name": "a", "to": nil},
		{"action": "create"},
		{"action": "rename", "name": "notes"},
		{"action": "rename", "name": "notes", "to": "notes"},
		{"action": "rename", "name": "unknown", "to": "other"},
		{"action": "delete", "name": "unknown"},
		{"action": "pins", "names": nil},
		{"action": "pins", "names": []any{"unknown"}},
		{"action": "membership", "names": []any{}},
		{"action": "repo", "name": "notes"},
		{"action": "create-with-prefix", "name": "notes", "prefix": "NEW"},
		{"action": "prefix", "name": "notes", "prefix": "no"},
	} {
		refused(bad, 400, "INVALID")
	}
	is("[notes] [notes] [notes]")

	ok(object{"action": "create-with-prefix", "name": "launch", "prefix": "GO"})
	ok(object{"action": "prefix", "name": "launch", "prefix": "LCH"})
	refused(object{"action": "create-with-prefix", "name": "second", "prefix": "LCH"}, 409, "STALE_HEAD")
	is("[launch notes] [notes] [notes]")
	// The number of a page fixes the prefix of its project.
	numbered := newPageID(f.Space(), id(90))
	f.request(t, "POST", BrowserManagementPath, f.signedSpaceRequest(t, "page.new", id(90), object{"pageId": numbered, "title": "Plan", "project": "launch"}), device(t, 2), 200)
	refused(object{"action": "prefix", "name": "launch", "prefix": "NEW"}, 409, "PROJECT_PREFIX_ISSUED")

	show := send(object{"action": "order-show", "name": "notes"}, 200)
	if order := show["projectOrder"].(object); len(show) != 2 || order["revision"] != 0.0 || len(order["items"].([]any)) != 0 {
		t.Fatal(show)
	}
	move := object{"action": "order-move", "name": "notes", "revision": 0, "item": id(1), "position": "last"}
	for _, conflict := range []bool{false, true} {
		got := send(move, 200)
		order := got["projectOrder"].(object)
		if len(got) != 3 || got["conflict"] != conflict || order["revision"] != 1.0 || !slices.Equal(order["items"].([]any), []any{id(1)}) {
			t.Fatal(got)
		}
	}
	refused(object{"action": "order-move", "name": "notes", "revision": 1, "item": id(1), "position": "first"}, 400, "INVALID")
	refused(object{"action": "order-move", "name": "notes", "revision": 1, "item": id(1), "position": object{"before": id(9)}}, 400, "INVALID")
	refused(object{"action": "order-show", "name": "unknown"}, 400, "INVALID")
	for _, extra := range []string{"revision", "item", "position"} {
		refused(object{"action": "order-show", "name": "notes", extra: nil}, 400, "INVALID")
	}
	refused(object{"action": "order-show", "name": "notes", "revision": nil, "item": ""}, 400, "INVALID")

	for i := range 21 {
		ok(object{"action": "create", "name": fmt.Sprintf("p%02d", i)})
	}
	many := []any{}
	for i := range 21 {
		many = append(many, fmt.Sprintf("p%02d", i))
	}
	refused(object{"action": "pins", "names": many}, 503, "CAPACITY")
	ok(object{"action": "delete", "name": "notes"})
	if got := projects(); strings.Contains(got, "notes") {
		t.Fatal(got)
	}
	if c, err := f.Catalog(t.Context()); err != nil || len(c.Pages) != 2 {
		t.Fatal("the page left with its project", err)
	}
}

// A browser sends the same bytes again when a reply was lost. By then somebody
// can have used the project again, which the second request must not undo.
func TestARepeatedProjectRequestChangesNothingAgain(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	f.create(t)
	assign := func(name string) {
		t.Helper()
		must(t, f.owner.Store.SetProjects(t.Context(), []colabstore.ProjectChange{{Page: id(1), Projects: []string{name}}}))
	}
	projects := func() string {
		t.Helper()
		c, err := f.Catalog(t.Context())
		must(t, err)
		return fmt.Sprint(c.Projects, c.Pages[0].Projects)
	}
	for i, payload := range []object{
		{"action": "delete", "name": "notes"},
		{"action": "rename", "name": "notes", "to": "other"},
	} {
		assign("notes")
		body := f.signedSpaceRequest(t, "project.manage", id(100+i), payload)
		first := f.request(t, "POST", BrowserManagementPath, body, device(t, 2), 200)
		assign("notes")
		before := projects()
		if again := f.request(t, "POST", BrowserManagementPath, body, device(t, 2), 200); string(again) != string(first) {
			t.Fatalf("the second answer %s, the first %s", again, first)
		}
		if got := projects(); got != before || !strings.Contains(got, "[notes]") {
			t.Fatalf("%v again: %s, before it %s", payload, got, before)
		}
		// Reads in between do not push the answer out.
		for n := range managedReplyLimit {
			show := f.signedSpaceRequest(t, "project.manage", id(1000+i*1000+n), object{"action": "order-show", "name": "notes"})
			f.request(t, "POST", BrowserManagementPath, show, device(t, 2), 200)
		}
		f.request(t, "POST", BrowserManagementPath, body, device(t, 2), 200)
		if got := projects(); got != before {
			t.Fatalf("%v after many reads: %s, before it %s", payload, got, before)
		}
		// Another request under the same ID is refused.
		other := f.signedSpaceRequest(t, "project.manage", id(100+i), object{"action": "create", "name": "new"})
		f.request(t, "POST", BrowserManagementPath, other, device(t, 2), 409)
	}

	// A refusal stays a refusal.
	late := f.signedSpaceRequest(t, "project.manage", id(110), object{"action": "delete", "name": "late"})
	f.request(t, "POST", BrowserManagementPath, late, device(t, 2), 400)
	assign("late")
	before := projects()
	f.request(t, "POST", BrowserManagementPath, late, device(t, 2), 400)
	if got := projects(); got != before {
		t.Fatalf("the refused delete again: %s, before it %s", got, before)
	}

	// Without room for one more answer, nothing is changed.
	keep := f.projects
	defer func() { f.projects = keep }()
	full := projectReplies{}
	until := uint64(time.Now().Add(time.Hour).UnixMilli())
	for n := range managedReplyLimit {
		full[id(5000+n)] = projectReply{until: until}
	}
	f.projects = full
	body := f.signedSpaceRequest(t, "project.manage", id(111), object{"action": "delete", "name": "late"})
	if got := f.request(t, "POST", BrowserManagementPath, body, device(t, 2), 503); !strings.Contains(string(got), "PROJECTS_BUSY") {
		t.Fatal(string(got))
	}
	if got := projects(); got != before {
		t.Fatalf("a delete without room: %s, before it %s", got, before)
	}
	// An expired answer makes room.
	full[id(5000)] = projectReply{until: 1}
	f.request(t, "POST", BrowserManagementPath, body, device(t, 2), 200)
}
