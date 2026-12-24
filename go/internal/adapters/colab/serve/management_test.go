package serve

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/test/clitest"
)

func TestBrowserManagementRequiresTheDeviceSignatureAndAnswersTheHead(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	f.create(t)
	seed := [32]byte{2}
	sign := ed25519.NewKeyFromSeed(seed[:])
	envelope := func(op string, payload object, key ed25519.PrivateKey, issued uint64, operation ...string) []byte {
		t.Helper()
		c, err := f.Catalog(t.Context())
		must(t, err)
		raw := wire(t, payload)
		r := colabmodel.ManagementRequest{Space: f.Space(), Page: id(1), ExpectedRevision: c.Revision, OperationID: op, Operation: "page.share", Payload: raw, SenderDevice: id(2), IssuedAt: issued, ExpiresAt: issued + 60_000}
		// Display-only operations name no revision.
		if len(operation) == 1 {
			r.Operation = operation[0]
			if r.Operation == "page.projects" || r.Operation == "page.pin" {
				r.ExpectedRevision = ""
			}
		}
		input, err := r.Encode()
		must(t, err)
		return wire(t, object{"request": encode(input), "payload": encode(raw), "signature": encode(ed25519.Sign(key, input))})
	}
	now := uint64(time.Now().UnixMilli())
	share := object{"pageId": id(1), "mode": "link"}
	code := func(raw []byte) string {
		var v struct{ Code string }
		must(t, json.Unmarshal(raw, &v))
		return v.Code
	}
	other := ed25519.NewKeyFromSeed(make([]byte, 32))
	if got := code(f.request(t, "POST", BrowserManagementPath, envelope(id(60), share, other, now), device(t, 2), 403)); got != "DENIED" {
		t.Fatal(got)
	}
	if got := code(f.request(t, "POST", BrowserManagementPath, envelope(id(61), share, sign, now-120_000), device(t, 2), 403)); got != "EXPIRED" {
		t.Fatal(got)
	}
	body := envelope(id(62), share, sign, now)
	first := f.request(t, "POST", BrowserManagementPath, body, device(t, 2), 200)
	var ack map[string]any
	must(t, json.Unmarshal(first, &ack))
	head, _ := ack["membershipHead"].(map[string]any)
	if len(ack) != 2 || ack["operationId"] != id(62) || len(head) != 2 || head["revision"] == nil || head["statementHash"] == nil {
		t.Fatalf("%s", first)
	}
	// A lost reply: the byte-identical request answers the same
	// acknowledgment and commits nothing more; other bytes under the same
	// operation are a conflict.
	if again := f.request(t, "POST", BrowserManagementPath, body, device(t, 2), 200); string(again) != string(first) {
		t.Fatalf("retry answered %s, first %s", again, first)
	}
	if got := code(f.request(t, "POST", BrowserManagementPath, envelope(id(62), object{"pageId": id(1), "mode": "private"}, sign, now), device(t, 2), 409)); got != "STALE_HEAD" {
		t.Fatal(got)
	}
	c, err := f.Catalog(t.Context())
	must(t, err)
	if c.Pages[0].Sharing != "link" {
		t.Fatal("share did not apply", c.Pages[0])
	}
	// Display-only: projects and a pin change the owner's list and answer the head.
	projects := object{"pages": []any{object{"pageId": id(1), "projects": []any{"Design"}}}}
	for i, req := range []struct {
		op      string
		payload object
	}{{"page.projects", projects}, {"page.pin", object{"pageId": id(1), "pinned": true}}} {
		var got map[string]any
		must(t, json.Unmarshal(f.request(t, "POST", BrowserManagementPath, envelope(id(63+2*i), req.payload, sign, now, req.op), device(t, 2), 200), &got))
		if got["operationId"] != id(63+2*i) || got["membershipHead"] == nil {
			t.Fatal(req.op, got)
		}
	}
	c, err = f.Catalog(t.Context())
	must(t, err)
	if len(c.Pages[0].Projects) != 1 || c.Pages[0].Projects[0] != "Design" || len(c.Projects) != 1 {
		t.Fatal("projects did not apply", c.Pages[0], c.Projects)
	}
	raw, _ := json.Marshal(c.Pages[0])
	if !strings.Contains(string(raw), `"pinned":true`) && !strings.Contains(string(raw), `"pin"`) {
		t.Fatalf("pin did not apply: %s", raw)
	}
	bad := object{"pages": []any{object{"pageId": id(1), "projects": []any{" bad"}}}}
	if got := code(f.request(t, "POST", BrowserManagementPath, envelope(id(66), bad, sign, now, "page.projects"), device(t, 2), 400)); got != "INVALID" {
		t.Fatal(got)
	}
	// Another device's context cannot carry this device's request.
	f.register(t, 3)
	f.request(t, "POST", BrowserManagementPath, body, device(t, 3), 403)
	f.request(t, "POST", BrowserManagementPath, envelope(id(67), object{"pageId": id(1)}, sign, now, "page.delete"), device(t, 2), 200)
	list, err := f.owner.Store.DeletedPages(t.Context(), f.owner.Key, 0)
	must(t, err)
	if len(list.Deleted) != 1 {
		t.Fatal(list)
	}
	if by := list.Deleted[0].By; by == nil || by.Kind != "device" || by.ID == nil || *by.ID != id(2) {
		t.Fatal(by)
	}

}

func (f *fixture) signedSpaceRequest(t *testing.T, operation, op string, payload object) []byte {
	t.Helper()
	seed := [32]byte{2}
	sign := ed25519.NewKeyFromSeed(seed[:])
	raw := wire(t, payload)
	now := uint64(time.Now().UnixMilli())
	r := colabmodel.ManagementRequest{Space: f.Space(), Page: colabmodel.SpaceScopePage, OperationID: op, Operation: operation, Payload: raw, SenderDevice: id(2), IssuedAt: now, ExpiresAt: now + 60_000}
	input, err := r.Encode()
	must(t, err)
	return wire(t, object{"request": encode(input), "payload": encode(raw), "signature": encode(ed25519.Sign(sign, input))})
}

func TestBrowserTemplateDefaultUsesMachineSettings(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	// Start both owners with the same user template and stale default.
	cli := start(t)
	program, err := clitest.CachedBuild(t.Context(), "../../../../cmd/tmt-colab")
	must(t, err)
	for _, space := range []*fixture{f, cli} {
		space.writer.Lock()
		err := space.owner.Create(t.Context(), id(1), space.local, object{"html": "plan", "meta": object{"title": "Planning", "template": object{"name": "weekly", "description": "Brief"}}})
		space.writer.Unlock()
		must(t, err)
		must(t, os.WriteFile(space.root+"/colab/settings.json", wire(t, object{"open": false, "defaultTemplate": "gone"}), 0600))
	}
	path := f.root + "/colab/settings.json"
	check := func(name, value string) {
		t.Helper()
		raw, err := os.ReadFile(path)
		must(t, err)
		want, err := os.ReadFile(cli.root + "/colab/settings.json")
		must(t, err)
		if !bytes.Equal(raw, want) {
			t.Fatalf("browser settings %s differ from CLI %s", raw, want)
		}
		var fields object
		must(t, strict(raw, &fields))
		stored, present := fields["defaultTemplate"]
		if fields["open"] != false || present != (value != "") || present && stored != value {
			t.Fatalf("stored settings: %s", raw)
		}
		var list TemplateListing
		must(t, strict(f.request(t, "GET", "/api/templates", nil, device(t, 2), 200), &list))
		if list.Default != name || list.Gone != "" || list.Selected().Name != name {
			t.Fatalf("fresh template listing: %+v", list)
		}
	}
	request := func(n int, payload object) []byte {
		t.Helper()
		return f.signedSpaceRequest(t, "template.default", id(n), payload)
	}
	save := func(n int, selector any, name string) []byte {
		t.Helper()
		body := request(n, object{"template": selector})
		var got object
		must(t, strict(f.request(t, "POST", BrowserManagementPath, body, device(t, 2), 200), &got))
		if len(got) != 2 || got["operationId"] != id(n) || got["default"] != name {
			t.Fatal(got)
		}
		arg, ok := selector.(string)
		if !ok {
			arg = "--reset"
		}
		// Run this checkout's CLI with the isolated root used by the release tests.
		released(t, program, cli.root, "template", "default", arg, "--json")
		return body
	}
	save(60, nil, "starter")
	check("starter", "")
	// A busy catalog must refuse the write without recording a success.
	f.templateSlot <- struct{}{}
	busy := f.request(t, "POST", BrowserManagementPath, request(61, object{"template": "board"}), device(t, 2), 503)
	<-f.templateSlot
	var refusal object
	must(t, strict(busy, &refusal))
	if refusal["code"] != "CAPACITY" {
		t.Fatal(refusal)
	}
	check("starter", "")
	board := save(61, "board", "board")
	check("board", "board")
	save(62, id(1), "weekly")
	check("weekly", id(1))
	save(63, "weekly", "weekly")
	check("weekly", id(1))
	// A delayed copy of an earlier request must not replace the newer choice.
	var replay object
	must(t, strict(f.request(t, "POST", BrowserManagementPath, board, device(t, 2), 200), &replay))
	if replay["operationId"] != id(61) || replay["default"] != "board" {
		t.Fatal(replay)
	}
	f.request(t, "POST", BrowserManagementPath, request(61, object{"template": nil}), device(t, 2), 409)
	f.request(t, "POST", BrowserManagementPath, request(64, object{"template": nil}), device(t, 3), 403)
	check("weekly", id(1))
	for i, payload := range []object{{}, {"other": nil}, {"template": nil, "other": 1}, {"template": false}, {"template": ""}, {"template": "missing"}} {
		var got object
		must(t, strict(f.request(t, "POST", BrowserManagementPath, request(70+i, payload), device(t, 2), 400), &got))
		if got["code"] != "INVALID" {
			t.Fatal(got)
		}
	}
	check("weekly", id(1))
	save(80, "starter", "starter")
	check("starter", "")
	// A damaged settings document is never replaced with a new one.
	must(t, os.WriteFile(path, []byte("{"), 0600))
	f.request(t, "POST", BrowserManagementPath, request(81, object{"template": "board"}), device(t, 2), 503)
	raw, err := os.ReadFile(path)
	must(t, err)
	if string(raw) != "{" {
		t.Fatal("damaged settings overwritten")
	}
}

func TestBrowserPageNewUsesTheOpenOwnerForTemplateReads(t *testing.T) {
	root, exe := privateRoot(t)
	s, err := openOwner(t.Context(), root, exe, false)
	must(t, err)
	t.Cleanup(func() { must(t, s.release()) })
	s.app, err = testApp()
	must(t, err)
	const source = "<p>Owner copy</p>"
	must(t, s.owner.Create(t.Context(), id(1), s.local, object{"html": source, "meta": object{
		"title": "Report", "layout": "column", "template": object{"name": "weekly", "description": "Brief"},
	}}))
	// The open owner has its decoder. Neither selector lookup nor copying
	// may construct another one from the server's executable path.
	s.exe = ""
	op := id(71)
	child := newPageID(s.Space(), op)
	_, err = s.newPage(t.Context(), op, wire(t, object{"pageId": child, "title": "Copy", "template": "weekly"}))
	must(t, err)
	v, err := s.owner.Read(t.Context(), child)
	must(t, err)
	if v.Content["html"] != source {
		t.Fatal("wrong template source", v.Content)
	}
}

func TestBrowserPageNewCopiesTheSelectedTemplate(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	const source = "<h2>Monday review</h2><p>One action</p>"
	must(t, f.owner.Create(t.Context(), id(1), f.local, object{"html": source, "meta": object{
		"title": "Review", "layout": "column", "template": object{"name": "weekly", "description": "Brief"},
	}}))
	op := id(70)
	child := newPageID(f.Space(), op)
	body := f.signedSpaceRequest(t, "page.new", op, object{"pageId": child, "title": "Copy", "template": id(1)})
	for range 2 {
		f.request(t, "POST", BrowserManagementPath, body, device(t, 2), 200)
		v, err := f.owner.Read(t.Context(), child)
		must(t, err)
		meta := v.Content["meta"].(object)
		from, _ := meta["fromTemplate"].(object)
		if v.Content["html"] != source || meta["layout"] != "column" || meta["template"] != nil ||
			from["name"] != "weekly" || from["revision"] != page.TemplateRevision(source) {
			t.Fatal("wrong template copy", v.Content)
		}
	}
}

func TestBrowserPageNewCreatesOnceAndAttachesUnderItsParent(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	f.create(t)
	post := func(op string, payload object, status int) map[string]any {
		t.Helper()
		body := f.signedSpaceRequest(t, "page.new", op, payload)
		var out map[string]any
		must(t, json.Unmarshal(f.request(t, "POST", BrowserManagementPath, body, device(t, 2), status), &out))
		return out
	}
	// Only a team's Work page takes a new page under it.
	post(id(69), object{"pageId": newPageID(f.Space(), id(69)), "title": "Loose", "parentPageId": id(1)}, 400)
	f.setTeam(t, id(1), "web")
	child := newPageID(f.Space(), id(70))
	want := object{"pageId": child, "title": "Plan", "parentPageId": id(1), "project": "Launch"}
	first := post(id(70), want, 200)
	if first["pageId"] != child || first["parentAttached"] != true || first["membershipHead"] == nil {
		t.Fatal(first)
	}
	again := post(id(70), want, 200)
	if again["pageId"] != child || again["parentAttached"] != true {
		t.Fatal("replay", again)
	}
	c, err := f.Catalog(t.Context())
	must(t, err)
	found := 0
	for _, p := range c.Pages {
		if p.ID == child && len(p.Projects) == 1 && p.Projects[0] == "Launch" {
			found++
		}
	}
	if found != 1 {
		t.Fatal("new page not listed once in its project", c.Pages)
	}
	graph, err := f.workGraph(t.Context())
	must(t, err)
	if !slices.Contains(graph[id(1)].children, any(child)) {
		t.Fatal("not attached", graph[id(1)])
	}
	// The list names the sub-page's parent and its place, for attach rules.
	listed, err := f.listed(t.Context())
	must(t, err)
	parented := false
	for _, p := range listed.Pages {
		var summary struct {
			Parent *struct {
				Page  string `json:"page"`
				Index int    `json:"index"`
			} `json:"parent"`
		}
		if p.ID == child && json.Unmarshal(p.Summary, &summary) == nil && summary.Parent != nil {
			parented = summary.Parent.Page == id(1) && summary.Parent.Index == 0
		}
	}
	if !parented {
		t.Fatal("list row has no parent")
	}
	post(id(71), object{"pageId": child, "title": "Wrong ID"}, 400)
}

// A design system's root (#8436): in a space with no page yet, page.new
// makes a top-level HTML page, the same page subpage.create would make, and
// a resend of the operation finds it.
func TestBrowserPageNewMakesATopLevelHTMLPageInAnEmptySpace(t *testing.T) {
	f := start(t)
	f.register(t, 2)
	c, err := f.Catalog(t.Context())
	must(t, err)
	if len(c.Pages) != 0 {
		t.Fatal("space not empty", c.Pages)
	}
	op := id(72)
	root := newPageID(f.Space(), op)
	body := f.signedSpaceRequest(t, "page.new", op, object{"pageId": root, "title": "Brio & co", "kind": "html"})
	for range 2 {
		var ack map[string]any
		must(t, json.Unmarshal(f.request(t, "POST", BrowserManagementPath, body, device(t, 2), 200), &ack))
		if _, attached := ack["parentAttached"]; ack["pageId"] != root || attached || ack["membershipHead"] == nil {
			t.Fatal(ack)
		}
	}
	v, err := f.owner.Read(t.Context(), root)
	must(t, err)
	meta := v.Content["meta"].(object)
	if v.Content["html"] != "<h1>Brio &amp; co</h1>\n" || meta["title"] != "Brio & co" || meta["layout"] != "column" || meta["pageType"] != nil {
		t.Fatal("not an HTML page", v.Content)
	}
	c, err = f.Catalog(t.Context())
	must(t, err)
	if len(c.Pages) != 1 || c.Pages[0].ID != root {
		t.Fatal("not listed once", c.Pages)
	}
	graph, err := f.workGraph(t.Context())
	must(t, err)
	for parent, node := range graph {
		if slices.Contains(node.children, any(root)) {
			t.Fatal("root has a parent", parent)
		}
	}
}

func (f *fixture) setTeam(t *testing.T, target, team string) {
	t.Helper()
	_, err := Edit(t.Context(), f.root, f.Server.exe, target, id(90), func(v *page.View) (colabdecoder.ContentEdit, error) {
		return colabdecoder.ContentEdit{Structured: object{"kind": "workfields", "action": "page.set", "body": object{"team": team}}}, nil
	})
	must(t, err)
}

func TestPagePinOverPrivateManagement(t *testing.T) {
	f := start(t)
	f.create(t)
	before, err := f.membershipHead(t.Context(), id(1))
	must(t, err)
	for i, pin := range []bool{true, false} {
		m := Management{Space: f.Space(), Page: id(1), ID: id(82 + i), Operation: "page.pin", Payload: encode(wire(t, object{"pageId": id(1), "pinned": pin}))}
		_, raw, err := Manage(t.Context(), f.root, f.exe, m)
		must(t, err)
		var ack object
		must(t, json.Unmarshal(raw, &ack))
		if ack["operationId"] != m.ID || string(wire(t, ack["membershipHead"])) != string(wire(t, before)) {
			t.Fatal(ack, before)
		}
		if pin {
			// An omitted value must not silently unpin the page.
			m.Payload = encode(wire(t, object{"pageId": id(1)}))
			if _, _, err := Manage(t.Context(), f.root, f.exe, m); err == nil {
				t.Fatal("accepted missing pinned")
			}
		}
		c, err := f.Catalog(t.Context())
		must(t, err)
		if c.Pages[0].Pinned != pin {
			t.Fatal(c.Pages[0])
		}
	}
}

func TestWorkOrderPreservesUnreadableRanks(t *testing.T) {
	members := orderMembers{"open": {}, "unknown": nil, "new": {}}
	old := []string{"unknown", "gone", "open"}
	got, err := members.move(old, OrderRequest{Item: "new", Position: "before", Before: "open"})
	if err != nil || !slices.Equal(got, []string{"unknown", "new", "open"}) {
		t.Fatal(got, err)
	}
	for _, before := range []string{"unknown", "gone"} {
		if _, err := members.move(old, OrderRequest{Item: "new", Position: "before", Before: before}); err == nil {
			t.Fatal(before)
		}
	}
	got, err = members.move(old, OrderRequest{Item: "open", Position: "before", Before: "open"})
	if err != nil || !slices.Equal(got, old) {
		t.Fatal(got, err)
	}
}

func TestTemplateSaveAdmission(t *testing.T) {
	const id = "10000000-0000-4000-8000-000000000001"
	const source = `<tmt-question data-id="` + id + `" data-agent="editor"></tmt-question>`
	meta := object{"creator": object{"agent": object{"name": "editor"}}}
	if err := templateQuestions(source, meta); err == nil || err.Error() != "COLAB_QUESTION_UNREGISTERED" {
		t.Fatal(err)
	}
	q := object{"id": id}
	meta["questions"] = []any{q}
	if err := templateQuestions(source, meta); err != nil {
		t.Fatal(err)
	}
	q["agent"] = object{"name": "other"}
	if err := templateQuestions(source, meta); err == nil || err.Error() != "COLAB_QUESTION_AGENT_MISMATCH" {
		t.Fatal(err)
	}
	if got := templateDescription(" Title\n  here "); got != "Title here" {
		t.Fatal(got)
	}
	if got := templateDescription(strings.Repeat("界", 67)); got != strings.Repeat("界", 66) {
		t.Fatal(got)
	}
	if got := TemplateRules("<!-- first\n rule --><!--   --><!--second--><!--open"); !slices.Equal(got, []string{"first rule", "second"}) {
		t.Fatal(got)
	}
}
