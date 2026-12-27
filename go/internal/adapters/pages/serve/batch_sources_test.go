package serve

import (
	"encoding/json"
	"os"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

func startBatches(t *testing.T) (*fixture, func(int, object) object) {
	t.Helper()
	f := start(t)
	f.create(t)
	f.register(t, 4)
	c := f.dial(t, 4)
	return f, func(n int, body object) object {
		t.Helper()
		f.send(t, c, "work", object{"operationId": id(n), "action": "subpage.createBatch", "body": body})
		return receive(t, c, "workresult")
	}
}

func (f *fixture) read(t *testing.T, key string) *page.View {
	t.Helper()
	f.writer.Lock()
	defer f.writer.Unlock()
	v, err := f.owner.Read(t.Context(), key)
	must(t, err)
	return v
}

// edit commits one work action on the parent as the owner, outside any request.
func (f *fixture) edit(t *testing.T, operation, action string, body object) {
	t.Helper()
	f.writer.Lock()
	defer f.writer.Unlock()
	view, err := f.owner.Read(t.Context(), id(1))
	must(t, err)
	pub, err := f.owner.PrepareContent(t.Context(), view, f.local, operation, colabdecoder.ContentEdit{Structured: object{"kind": "work", "action": action, "body": body}})
	must(t, err)
	_, _, err = f.owner.Commit(t.Context(), pub)
	must(t, err)
}

func (f *fixture) catalogRows(t *testing.T) map[string]colabstore.CatalogPage {
	t.Helper()
	catalog, err := f.Catalog(t.Context())
	must(t, err)
	rows := map[string]colabstore.CatalogPage{}
	for _, row := range catalog.Pages {
		rows[row.ID] = row
	}
	return rows
}

func admitted(body object, batch bool) bool {
	_, _, ok := newSubpages(body, batch)
	return ok
}

func TestBatchRequestShape(t *testing.T) {
	raw, err := os.ReadFile("../../../../../extensions/tmt-colab/contracts/vectors/subpage-batch-v1.json")
	must(t, err)
	var vector struct {
		Cases []struct {
			Name     string
			Admitted bool
			Body     object
		}
	}
	must(t, json.Unmarshal(raw, &vector))
	if len(vector.Cases) == 0 {
		t.Fatal("no cases")
	}
	for _, c := range vector.Cases {
		if got := admitted(c.Body, true); got != c.Admitted {
			t.Errorf("%s: admitted %v", c.Name, got)
		}
	}
	batch := func(n int, source string) object {
		titles, sources := make([]any, n), make([]any, n)
		for i := range n {
			titles[i], sources[i] = "One", source
		}
		return object{"titles": titles, "format": "html", "sources": sources}
	}
	if !admitted(batch(batchSources, ""), true) || admitted(batch(batchSources+1, ""), true) {
		t.Error("the page limit moved")
	}
	half := strings.Repeat("a", batchSourceBytes/2)
	if !admitted(batch(2, half), true) || admitted(batch(2, half+"a"), true) {
		t.Error("the source limit does not count the whole batch")
	}
	if single := (object{"title": "One", "format": "html", "source": "<p>x</p>"}); admitted(single, false) {
		t.Error("a single create took a source")
	}
}

func TestBatchMakesEachPageWithItsSource(t *testing.T) {
	f, send := startBatches(t)
	sources := []string{"<h1>One &amp; only</h1>\n<p>漢字</p>", "", "<script type=\"application/json\">{\"a\":1}</script>"}
	out := send(91, object{"titles": []string{"One", "Two", "Three"}, "format": "html", "sources": sources})
	if out["state"] != "committed" || out["nextIndex"] != float64(3) {
		t.Fatal(out)
	}
	rows := f.catalogRows(t)
	for i, entry := range out["entries"].([]any) {
		entry := entry.(object)
		child := entry["childPage"].(string)
		view := f.read(t, child)
		if view.Content["html"] != sources[i] || view.Content["meta"].(object)["layout"] != "column" {
			t.Fatal(view.Content)
		}
		if revision := entry["contentRevision"]; revision != rows[child].ContentRevision || revision == "" {
			t.Fatalf("the reply names %v, the list %s", revision, rows[child].ContentRevision)
		}
		// One content commit by the owner's own writer, and nothing else.
		snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, child)
		must(t, err)
		written := 0
		for _, cut := range snap.Cuts {
			if cut.TailHeadSeq == "0" {
				continue
			}
			written++
			if cut.StreamID != f.local.ID || cut.Namespace != "content" || cut.TailHeadSeq != "1" {
				t.Fatalf("%+v", cut)
			}
		}
		if written != 1 {
			t.Fatalf("%+v", snap.Cuts)
		}
		// An ordinary save continues that stream.
		f.writer.Lock()
		pub, err := f.owner.PrepareContent(t.Context(), view, f.local, id(60+i), colabdecoder.ContentEdit{Source: sources[i] + "<p>edited</p>"})
		must(t, err)
		_, _, err = f.owner.Commit(t.Context(), pub)
		f.writer.Unlock()
		must(t, err)
		if f.catalogRows(t)[child].ContentRevision == entry["contentRevision"] {
			t.Fatal("an edit kept the content revision")
		}
	}
	// A page that starts with its title carries no revision: the request did not name its text.
	if out = send(92, object{"titles": []string{"Four"}, "format": "html"}); out["entries"].([]any)[0].(object)["contentRevision"] != nil {
		t.Fatal(out)
	}
}

func TestARefusedSourceMakesNoPage(t *testing.T) {
	f, send := startBatches(t)
	second := "Page 2 was refused, so no page was made."
	for n, c := range []struct {
		body    object
		message any
	}{
		{object{"titles": []string{"One", "Two"}, "format": "html", "sources": []string{"<p>1</p>"}}, nil},
		{object{"titles": []string{"One", "Two"}, "sources": []string{"<p>1</p>", "<p>2</p>"}}, nil},
		{object{"titles": []string{"One", "Two"}, "format": "html", "sources": []any{"<p>1</p>", 2}}, second},
		{object{"titles": []string{"One", " "}, "format": "html", "sources": []string{"<p>1</p>", "<p>2</p>"}}, second},
		{object{"titles": []string{"One", "Two"}, "format": "html", "sources": []string{"<p>1</p>", strings.Repeat("a", batchSourceBytes)}}, second},
	} {
		out := send(80+n, c.body)
		if out["state"] != "rejected" || out["code"] != "COLAB_INVALID" || out["message"] != c.message || out["nextIndex"] != float64(0) {
			t.Fatal(n, out)
		}
	}
	if pages := f.catalogRows(t); len(pages) != 1 {
		t.Fatal(pages)
	}
	if meta := f.read(t, id(1)).Content["meta"].(object); meta["work"] != nil {
		t.Fatal(meta)
	}
}

func (f *fixture) children(t *testing.T) []any {
	t.Helper()
	work, _ := f.read(t, id(1)).Content["meta"].(object)["work"].(object)
	order, _ := work["order"].([]any)
	return order
}

// written is how many updates the owner's writer has committed to the parent.
func (f *fixture) written(t *testing.T) string {
	t.Helper()
	snap, err := f.owner.Store.Snapshot(t.Context(), f.owner.Key, id(1))
	must(t, err)
	for _, cut := range snap.Cuts {
		if cut.StreamID == f.local.ID && cut.Namespace == "content" {
			return cut.TailHeadSeq
		}
	}
	return "0"
}

// Every page is listed by one update of the parent, and the request is kept
// with it: the same request is answered again, any other one is refused.
func TestABatchIsOneParentUpdateBoundToItsRequest(t *testing.T) {
	f, send := startBatches(t)
	before := f.written(t)
	body := func(titles, sources []string) object {
		return object{"titles": titles, "format": "html", "sources": sources}
	}
	titles, sources := []string{"One", "Two", "Three"}, []string{"<p>1</p>", "<p>2</p>", "<p>3</p>"}
	first := send(91, body(titles, sources))
	if first["state"] != "committed" || len(f.children(t)) != 3 {
		t.Fatal(first)
	}
	start, _ := strconv.Atoi(before)
	if after := f.written(t); after != strconv.Itoa(start+1) {
		t.Fatalf("the parent went from update %s to %s", before, after)
	}
	again := send(91, body(titles, sources))
	if again["state"] != "committed" || again["revision"] != first["revision"] || again["nextIndex"] != float64(3) {
		t.Fatal(again)
	}
	for i, entry := range again["entries"].([]any) {
		entry := entry.(object)
		if entry["childPage"] != f.children(t)[i] || entry["contentRevision"] != nil {
			t.Fatal(entry)
		}
	}
	for _, changed := range []object{
		body([]string{"One", "Other", "Three"}, sources),
		body(titles, []string{"<p>1</p>", "<p>2</p>", "<p>other</p>"}),
		body(append(titles, "Four"), append(sources, "<p>4</p>")),
		{"titles": titles, "format": "html"},
	} {
		if out := send(91, changed); out["state"] != "rejected" || out["code"] != "COLAB_INVALID" || out["nextIndex"] != float64(0) {
			t.Fatal(out)
		}
	}
	if len(f.children(t)) != 3 || len(f.catalogRows(t)) != 4 {
		t.Fatal("a refused resend changed something")
	}
	// A lost reply is answered with the pages too.
	c := f.dial(t, 4)
	f.send(t, c, "savestatus", object{"operationId": id(91)})
	if status := receive(t, c, "saveresult"); status["state"] != "committed" || status["revision"] != first["revision"] || !reflect.DeepEqual(status["entries"], again["entries"]) || status["nextIndex"] != float64(3) {
		t.Fatal(status)
	}
}

// An earlier version listed each page by its own update. When it stopped
// halfway, the same request lists exactly the pages that no page lists yet.
func TestAResentBatchFinishesAnOlderServesHalf(t *testing.T) {
	f, send := startBatches(t)
	titles := []string{"One", "Two", "Three", "Four"}
	pages := make([]string, len(titles))
	// Two pages made and listed, a third one only made, the fourth not begun.
	for i := range titles {
		entry := workID("subpage-batch-entry", f.Space(), id(91)+":"+strconv.Itoa(i))
		pages[i] = childID(f.Space(), entry)
		if i == 3 {
			break
		}
		f.writer.Lock()
		err := f.owner.Create(t.Context(), pages[i], f.local, object{"meta": object{"title": titles[i], "layout": "column"}, "html": "<p>old</p>"})
		f.writer.Unlock()
		must(t, err)
		if i < 2 {
			f.edit(t, entry, "subpage.attach", object{"pageId": pages[i]})
		}
	}
	// Somebody took the second one off the list since.
	f.edit(t, id(60), "subpage.detach", object{"pageId": pages[1]})
	out := send(91, object{"titles": titles, "format": "html", "sources": []string{"<p>new</p>", "<p>new</p>", "<p>new</p>", "<p>new</p>"}})
	entries := out["entries"].([]any)
	if out["state"] != "committed" || len(entries) != 4 {
		t.Fatal(out)
	}
	for i, want := range []string{"<p>old</p>", "<p>old</p>", "<p>old</p>", "<p>new</p>"} {
		entry := entries[i].(object)
		if entry["childPage"] != pages[i] {
			t.Errorf("entry %d names %v", i, entry["childPage"])
		}
		if got := f.read(t, pages[i]).Content["html"]; got != want {
			t.Errorf("page %d holds %v", i, got)
		}
		// Only the page made by this request is known to hold its source.
		if (entry["contentRevision"] != nil) != (i == 3) {
			t.Errorf("page %d: %v", i, entry)
		}
	}
	if order := f.children(t); !reflect.DeepEqual(order, []any{pages[0], pages[2], pages[3]}) {
		t.Fatal(order)
	}
	// The finished batch is recorded: the resend answers it and lists nothing twice.
	if again := send(91, object{"titles": titles, "format": "html", "sources": []string{"<p>new</p>", "<p>new</p>", "<p>new</p>", "<p>new</p>"}}); again["state"] != "committed" || again["revision"] != out["revision"] || len(f.children(t)) != 3 {
		t.Fatal(again)
	}
}

// A batch the parent cannot list whole makes no page.
func TestABatchThatDoesNotFitMakesNoPage(t *testing.T) {
	f, send := startBatches(t)
	listed := make([]any, 255)
	for i := range listed {
		listed[i] = id(1000 + i)
	}
	f.edit(t, id(60), "subpage.attachAll", object{"pageIds": listed})
	if out := send(93, object{"titles": []string{"One", "Two"}}); out["state"] != "rejected" || out["nextIndex"] != float64(0) {
		t.Fatal(out)
	}
	if len(f.children(t)) != 255 || len(f.catalogRows(t)) != 1 {
		t.Fatal("a refused batch made a page")
	}
	if out := send(94, object{"titles": []string{"Last"}}); out["state"] != "committed" || len(f.children(t)) != 256 {
		t.Fatal(out)
	}
}

// Only the serve lists pages in one update; a browser that asks is refused.
func TestABrowserCannotAttachAll(t *testing.T) {
	f, send := startBatches(t)
	child := send(91, object{"titles": []string{"One"}})["entries"].([]any)[0].(object)["childPage"]
	c := f.dial(t, 4)
	f.send(t, c, "work", object{"operationId": id(92), "action": "subpage.detach", "body": object{"pageId": child}})
	if out := receive(t, c, "workresult"); out["state"] != "committed" {
		t.Fatal(out)
	}
	f.send(t, c, "work", object{"operationId": id(93), "action": "subpage.attachAll", "body": object{"pageIds": []any{child}}})
	if got := receive(t, c, "error"); got["code"] != "INVALID" {
		t.Fatal(got)
	}
	if order := f.children(t); len(order) != 0 {
		t.Fatal(order)
	}
}

func TestAReaderCannotSendABatch(t *testing.T) {
	f := start(t)
	f.create(t)
	f.managePage(t, id(1), "page.share", object{"pageId": id(1), "mode": "link"})
	session := f.session(t, f.addPagesLink(t, id(50), [32]byte{5}, []string{id(1)}), 200)
	c := f.dialReader(t, session["token"].(string))
	msg := object{"version": 1, "space": f.Space(), "page": id(1), "epoch": session["epoch"], "type": "work", "operationId": id(91), "action": "subpage.createBatch", "body": object{"titles": []string{"One"}, "format": "html", "sources": []string{"<p>x</p>"}}}
	must(t, c.Write(t.Context(), 1, wire(t, msg)))
	if got := receive(t, c, "error"); got["code"] != "DENIED" {
		t.Fatal(got)
	}
	if pages := f.catalogRows(t); len(pages) != 1 {
		t.Fatal(pages)
	}
}
