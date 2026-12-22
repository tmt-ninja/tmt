package serve

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// The two domains and UUID bits are shared with Rust subpage_create.rs.
func workID(domain, space, op string) string {
	b := sha256.Sum256([]byte("tmt-colab/" + domain + "/v1\x00" + space + "\x00" + op))
	b[6] = b[6]&15 | 64
	b[8] = b[8]&63 | 128
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
func childID(space, op string) string { return workID("convert", space, op) }

type workLinks struct {
	revision, state string
	children        []any
	legacy, shell   bool
}
type workGraph map[string]workLinks

// An unrelated child creation advances the space membership head without
// changing existing edges. Cache by page content progress under the writer.
func (s *Server) workGraph(ctx context.Context) (workGraph, error) {
	c, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	// The page list shows no archived page and so never stores its row.
	archived := map[string]pageDisplay{}
	g, err := readWorkGraph(ctx, s.owner, c, s.links, func(row colabstore.CatalogPage, v *page.View) {
		if row.Archived {
			archived[row.ID] = displayOf(v, nil)
		}
	})
	if err == nil {
		s.links = g
		s.keepDisplays(ctx, archived)
	}
	return g, err
}

// parentLink is where one sub-page sits under its parent.
type parentLink struct {
	page  string
	index int
}

// parents maps each attached page to its first parent and its place there.
func (g workGraph) parents() map[string]parentLink {
	out := map[string]parentLink{}
	for _, parent := range slices.Sorted(maps.Keys(g)) {
		for index, child := range g[parent].children {
			if id, ok := child.(string); ok {
				if _, seen := out[id]; !seen {
					out[id] = parentLink{parent, index}
				}
			}
		}
	}
	return out
}

// CanAttach applies the served attach admission to a caller's own snapshot.
func CanAttach(ctx context.Context, o *page.Owner, parent, child string, create bool) (bool, error) {
	c, err := o.Store.Catalog(ctx, o.Key)
	if err != nil {
		return false, err
	}
	g, err := readWorkGraph(ctx, o, c, nil, func(colabstore.CatalogPage, *page.View) {})
	if err != nil {
		return false, err
	}
	return g.canAttach(parent, child, create), nil
}

func linksOf(meta object) (workLinks, error) {
	link := workLinks{shell: meta["pageType"] == "shell"}
	link.state, _ = meta["pageState"].(string)
	if work, ok := meta["work"].(object); ok {
		children, err := colabschema.WorkChildren(work)
		if err != nil {
			return workLinks{}, err
		}
		link.children = children
		_, link.legacy = work["tasks"]
	}
	return link, nil
}

// readWorkGraph takes a page's links from the cache, its stored row or the page
// itself, and passes every page it had to read, at its listed revision, to read.
func readWorkGraph(ctx context.Context, o *page.Owner, c *colabstore.Catalog, cache workGraph, read func(colabstore.CatalogPage, *page.View)) (workGraph, error) {
	g := make(workGraph, len(c.Pages))
	var missing []colabstore.CatalogPage
	for _, row := range c.Pages {
		if known, ok := cache[row.ID]; ok && row.ContentRevision != "" && known.revision == row.ContentRevision {
			g[row.ID] = known
			continue
		}
		missing = append(missing, row)
	}
	stored := storedDisplays(ctx, o, missing)
	for _, row := range missing {
		if d, ok := stored[row.ID]; ok {
			d.links.revision = row.ContentRevision
			g[row.ID] = d.links
			continue
		}
		v, err := o.Read(ctx, row.ID)
		if err != nil {
			return nil, err
		}
		meta, _ := v.Content["meta"].(object)
		link, err := linksOf(meta)
		if err != nil {
			return nil, err
		}
		if v.Revision == row.Revision {
			link.revision = row.ContentRevision
			read(row, v)
		}
		g[row.ID] = link
	}
	return g, nil
}

// A healthy component has at most one parent per page and exactly one
// root. An attach must join two different components at the child's root.
func (g workGraph) canAttach(parent, child string, create bool) bool {
	base, ok := g[parent]
	if !ok || base.legacy || base.shell || parent == child || !colabmodel.ValidGeneratedID(child) || len(base.children) >= 256 {
		return false
	}
	if _, ok := g[child]; !ok && !create {
		return false
	}
	parents := map[string][]string{}
	for id, row := range g {
		for _, key := range row.children {
			target := key.(string)
			parents[target] = append(parents[target], id)
		}
	}
	seen := map[string]bool{}
	healthy := func(start string) bool {
		stack := []string{start}
		roots := 0
		for len(stack) > 0 {
			id := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if seen[id] {
				continue
			}
			seen[id] = true
			switch len(parents[id]) {
			case 0:
				roots++
			case 1:
				stack = append(stack, parents[id][0])
			default:
				return false
			}
			for _, key := range g[id].children {
				stack = append(stack, key.(string))
			}
		}
		return roots == 1
	}
	return len(parents[child]) == 0 && healthy(parent) && !seen[child] && healthy(child)
}

// A batch that brings its pages' HTML stays well inside one frame and one
// work reply.
const (
	batchSources     = 32
	batchSourceBytes = 48 << 10
)

// newSubpage is one page a request asks for. Source is nil when the page
// starts with only its title.
type newSubpage struct {
	title  string
	html   bool
	source *string
}

// newSubpages reads a request's pages. A refusal names the entry at fault,
// counted from 1, or 0 for the request as a whole.
func newSubpages(body object, batch bool) (pages []newSubpage, refused int, ok bool) {
	size := 1
	format, html := body["format"]
	if html {
		if format != "html" {
			return nil, 0, false
		}
		size++
	}
	values := []any{body["title"]}
	var sources []any
	if batch {
		values, _ = body["titles"].([]any)
		if value, found := body["sources"]; found {
			sources, _ = value.([]any)
			if !html || len(sources) != len(values) || len(sources) > batchSources {
				return nil, 0, false
			}
			size++
		}
	}
	if len(body) != size || len(values) == 0 || len(values) > 128 {
		return nil, 0, false
	}
	pages = make([]newSubpage, len(values))
	total := 0
	for i, value := range values {
		title, _ := value.(string)
		if len(title) > 512 || strings.ContainsFunc(title, unicode.IsControl) || strings.TrimSpace(title) == "" {
			return nil, i + 1, false
		}
		pages[i] = newSubpage{title: strings.TrimSpace(title), html: html}
		if sources != nil {
			source, text := sources[i].(string)
			if total += len(source); !text || total > batchSourceBytes || !validSource([]byte(source)) {
				return nil, i + 1, false
			}
			pages[i].source = &source
		}
	}
	return pages, 0, true
}

func (n newSubpage) content() object {
	meta := object{"title": n.title}
	if !n.html {
		meta["pageType"] = "blocks"
		return object{"meta": meta, "html": "", "blocks": object{}}
	}
	meta["layout"] = "column"
	if n.source != nil {
		return object{"meta": meta, "html": *n.source}
	}
	escaped := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(n.title)
	return object{"meta": meta, "html": "<h1>" + escaped + "</h1>\n"}
}

func (p *peer) createSubpages(ctx context.Context, f frame, body object, reply func(object) error) error {
	batch := f.Action == "subpage.createBatch"
	entries := []object{}
	finish := func(result object) error {
		if batch {
			result["operationId"] = f.Operation
			result["entries"] = entries
			result["nextIndex"] = len(entries)
		}
		return reply(result)
	}
	refuse := func(code string, entry int) error {
		result := object{"operationId": f.Operation, "state": "rejected", "code": code}
		if entry > 0 {
			result["message"] = fmt.Sprintf("Page %d was refused, so no page was made.", entry)
		}
		return finish(result)
	}
	pages, refused, ok := newSubpages(body, batch)
	if !ok || batch && len(f.Body) > 48<<10 {
		return refuse("COLAB_INVALID", refused)
	}
	s := p.server
	// Every page's content is checked before the first page is made.
	contents := make([]*page.NewContent, len(pages))
	for i, n := range pages {
		var err error
		if contents[i], err = s.owner.NewContent(ctx, n.content()); err != nil {
			return refuse(contentCode(err), i+1)
		}
	}
	graph, err := s.workGraph(ctx)
	if err != nil {
		return err
	}
	if !batch {
		return p.createSubpage(ctx, f, graph, contents[0], reply)
	}
	epoch, _ := colabmodel.Decimal(f.Epoch, false)
	if err := s.owner.Store.AdmitDevice(ctx, s.owner.Key, p.device, f.Page, epoch); err != nil {
		return err
	}
	request := colabstore.Batch{Pages: len(pages), Digest: batchDigest(pages)}
	old, err := s.owner.Store.Recorded(ctx, f.Space, f.Page, f.Epoch, s.local.ID, f.Operation)
	if err != nil {
		return err
	}
	if old != nil {
		if old.Batch == nil || *old.Batch != request {
			return finish(object{"operationId": f.Operation, "state": "rejected", "code": "COLAB_INVALID", "message": "This batch was sent before with other pages."})
		}
		entries = batchEntries(f, old)
		return finish(p.saveResult(f, old))
	}
	planned := make([]object, len(pages))
	for i := range pages {
		planned[i] = batchEntry(f, i)
	}
	list, ok, err := p.unlisted(ctx, f, graph, planned)
	if err != nil {
		return err
	}
	if !ok {
		return refuse("COLAB_INVALID", 0)
	}
	for i, n := range pages {
		if err := s.owner.Store.AdmitDevice(ctx, s.owner.Key, p.device, f.Page, epoch); err != nil {
			return err
		}
		child := planned[i]["childPage"].(string)
		if _, exists := graph[child]; !exists {
			if err := s.owner.CreateChecked(ctx, child, s.local, contents[i]); err != nil {
				return err
			}
			// Only a page made now is known to hold the source this request sent.
			if n.source != nil {
				if planned[i]["contentRevision"], err = s.owner.Store.ListedContentRevision(ctx, child); err != nil {
					return err
				}
			}
		}
		entries = append(entries, planned[i])
		s.gate.Lock()
		s.pending[f.Operation] = pendingSave{scope: f.scope, entries: entries}
		s.gate.Unlock()
	}
	if len(list) == 0 {
		view, err := s.owner.Read(ctx, f.Page)
		if err != nil {
			return err
		}
		return finish(object{"operationId": f.Operation, "state": "committed", "revision": view.Revision})
	}
	f.batch = &request
	edit := colabdecoder.ContentEdit{Structured: object{"kind": "work", "action": "subpage.attachAll", "body": object{"pageIds": list}}}
	// The tab hears the pages it asked for before the result that names them.
	var result object
	if err := p.publishLocked(ctx, f, edit, func(out object) error { result = out; return nil }); err != nil {
		return err
	}
	return finish(result)
}

// batchDigest names what a batch asked for: its admitted titles and sources.
func batchDigest(pages []newSubpage) string {
	asked := make([]object, len(pages))
	for i, n := range pages {
		asked[i] = object{"title": n.title, "html": n.html, "source": n.source}
	}
	data, _ := json.Marshal(asked)
	return digest(data)
}

// batchEntry is the page a batch makes at one index. Its IDs depend only on
// the batch ID, so a resend finds the page.
func batchEntry(f frame, index int) object {
	operation := workID("subpage-batch-entry", f.Space, fmt.Sprintf("%s:%d", f.Operation, index))
	return object{"operationId": operation, "state": "committed", "childPage": childID(f.Space, operation)}
}

// batchEntries are the pages of a recorded batch.
func batchEntries(f frame, out *colabstore.Outcome) []object {
	entries := []object{}
	if out.Status == "committed" {
		for i := range out.Batch.Pages {
			entries = append(entries, batchEntry(f, i))
		}
	}
	return entries
}

// unlisted returns the batch's pages the parent must still list, in order, and
// whether it may list them all. A page that already has a parent stays there,
// and so does one that an earlier version listed under its own entry and
// somebody took off the list since.
func (p *peer) unlisted(ctx context.Context, f frame, graph workGraph, entries []object) ([]any, bool, error) {
	list := []any{}
	placed := graph.parents()
	next := maps.Clone(graph)
	for _, entry := range entries {
		child := entry["childPage"].(string)
		if _, ok := placed[child]; ok {
			continue
		}
		if _, exists := graph[child]; exists {
			old, err := p.server.owner.Store.Recorded(ctx, f.Space, f.Page, f.Epoch, p.server.local.ID, entry["operationId"].(string))
			if err != nil {
				return nil, false, err
			}
			if old != nil && old.Status == "committed" {
				continue
			}
		}
		if !next.canAttach(f.Page, child, true) {
			return nil, false, nil
		}
		parent := next[f.Page]
		parent.children = append(slices.Clone(parent.children), child)
		next[f.Page] = parent
		if _, exists := next[child]; !exists {
			next[child] = workLinks{}
		}
		list = append(list, child)
	}
	return list, true, nil
}

// createSubpage makes one page and attaches it.
func (p *peer) createSubpage(ctx context.Context, f frame, graph workGraph, content *page.NewContent, reply func(object) error) error {
	s := p.server
	epoch, _ := colabmodel.Decimal(f.Epoch, false)
	if err := s.owner.Store.AdmitDevice(ctx, s.owner.Key, p.device, f.Page, epoch); err != nil {
		return err
	}
	child := childID(f.Space, f.Operation)
	old, err := s.owner.Store.Recorded(ctx, f.Space, f.Page, f.Epoch, s.local.ID, f.Operation)
	if err != nil {
		return err
	}
	_, exists := graph[child]
	if old != nil {
		result := p.saveResult(f, old)
		if exists {
			result["childPage"] = child
		}
		return reply(result)
	}
	refused := object{"operationId": f.Operation, "state": "rejected", "code": "COLAB_INVALID"}
	if exists {
		refused["childPage"] = child
	}
	if !graph.canAttach(f.Page, child, true) {
		return reply(refused)
	}
	if !exists {
		if err := s.owner.CreateChecked(ctx, child, s.local, content); err != nil {
			return err
		}
	}
	edit := colabdecoder.ContentEdit{Structured: object{"kind": "work", "action": "subpage.attach", "body": object{"pageId": child}}}
	return p.publishLocked(ctx, f, edit, func(out object) error {
		out["childPage"] = child
		return reply(out)
	})
}
