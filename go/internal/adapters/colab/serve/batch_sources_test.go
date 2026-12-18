package serve

import (
	"encoding/json"
	"os"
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

// A serve that stops halfway keeps the pages it made. The browser sends the
// same request again: what exists stays as it was first made.
func TestAResentBatchKeepsWhatItMade(t *testing.T) {
	f, send := startBatches(t)
	first := send(91, object{"titles": []string{"One"}, "format": "html", "sources": []string{"<p>first</p>"}})
	// The second page was made, and the serve stopped before it was listed.
	orphan := childID(f.Space(), workID("subpage-batch-entry", f.Space(), id(91)+":1"))
	f.writer.Lock()
	err := f.owner.Create(t.Context(), orphan, f.local, object{"meta": object{"title": "Two", "layout": "column"}, "html": "<p>second</p>"})
	f.writer.Unlock()
	must(t, err)
	out := send(91, object{"titles": []string{"One", "Two", "Three"}, "format": "html", "sources": []string{"<p>changed</p>", "<p>changed</p>", "<p>third</p>"}})
	entries := out["entries"].([]any)
	if out["state"] != "committed" || len(entries) != 3 || entries[0].(object)["childPage"] != first["entries"].([]any)[0].(object)["childPage"] || entries[1].(object)["childPage"] != orphan {
		t.Fatal(out)
	}
	for i, want := range []string{"<p>first</p>", "<p>second</p>", "<p>third</p>"} {
		entry := entries[i].(object)
		if got := f.read(t, entry["childPage"].(string)).Content["html"]; got != want {
			t.Errorf("page %d holds %v", i, got)
		}
		// Only the page made by this request is known to hold its source.
		if (entry["contentRevision"] != nil) != (i == 2) {
			t.Errorf("page %d: %v", i, entry)
		}
	}
	if order := f.read(t, id(1)).Content["meta"].(object)["work"].(object)["order"].([]any); len(order) != 3 {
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
