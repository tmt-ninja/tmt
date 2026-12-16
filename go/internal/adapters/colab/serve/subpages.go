package serve

import (
	"context"
	"crypto/sha256"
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
	g, err := readWorkGraph(ctx, s.owner, c, s.links)
	if err == nil {
		s.links = g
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
	g, err := readWorkGraph(ctx, o, c, nil)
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

func readWorkGraph(ctx context.Context, o *page.Owner, c *colabstore.Catalog, cache workGraph) (workGraph, error) {
	g := make(workGraph, len(c.Pages))
	for _, row := range c.Pages {
		if known, ok := cache[row.ID]; ok && row.ContentRevision != "" && known.revision == row.ContentRevision {
			g[row.ID] = known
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

func subpageTitles(body object, batch bool) ([]string, bool) {
	size := 1
	if format, ok := body["format"]; ok {
		if format != "html" {
			return nil, false
		}
		size++
	}
	if len(body) != size {
		return nil, false
	}
	values := []any{body["title"]}
	if batch {
		values, _ = body["titles"].([]any)
	}
	if len(values) == 0 || len(values) > 128 {
		return nil, false
	}
	titles := make([]string, len(values))
	for i, value := range values {
		title, _ := value.(string)
		if len(title) > 512 || strings.ContainsFunc(title, unicode.IsControl) || strings.TrimSpace(title) == "" {
			return nil, false
		}
		titles[i] = strings.TrimSpace(title)
	}
	return titles, body["format"] == "html"
}

func (p *peer) createSubpages(ctx context.Context, f frame, body object, reply func(object) error) (err error) {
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
	titles, html := subpageTitles(body, batch)
	if titles == nil || batch && len(f.Body) > 48<<10 {
		return finish(object{"operationId": f.Operation, "state": "rejected", "code": "COLAB_INVALID"})
	}
	graph, err := p.server.workGraph(ctx)
	if err != nil {
		return err
	}
	if !batch {
		// A new share advances membership. Send the receipt before the
		// broadcast, which may require the caller to refresh its admission.
		return p.createSubpage(ctx, f, graph, titles[0], html, reply)
	}
	// The requester cannot consume intervening broadcasts until it has
	// the new membership head. Other subscribers continue independently.
	s := p.server
	s.hub.Lock()
	p.batchReply = p.subscribed && p.scope == f.scope
	s.hub.Unlock()
	defer func() {
		s.hub.Lock()
		defer s.hub.Unlock()
		missed := p.batchReply && !p.subscribed
		p.batchReply = false
		if missed && err == nil {
			err = colabstore.ErrResync
		}
	}()
	var result object
	for i, title := range titles {
		entry := f
		entry.Operation = workID("subpage-batch-entry", f.Space, fmt.Sprintf("%s:%d", f.Operation, i))
		err := p.createSubpage(ctx, entry, graph, title, html, func(out object) error { result = out; return nil })
		if err != nil {
			return err
		}
		if result["state"] != "committed" && result["state"] != "unchanged" {
			return finish(result)
		}
		entries = append(entries, object{"operationId": entry.Operation, "state": result["state"], "childPage": result["childPage"]})
		s.gate.Lock()
		s.pending[f.Operation] = pendingSave{scope: f.scope, entries: entries}
		s.gate.Unlock()
	}
	return finish(object{"state": "committed", "revision": result["revision"]})
}

func (p *peer) createSubpage(ctx context.Context, f frame, graph workGraph, title string, html bool, reply func(object) error) error {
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
		meta := object{"title": title}
		content := object{"meta": meta, "html": ""}
		if html {
			meta["layout"] = "column"
			escaped := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(title)
			content["html"] = "<h1>" + escaped + "</h1>\n"
		} else {
			meta["pageType"] = "blocks"
			content["blocks"] = object{}
		}
		if err := s.owner.Create(ctx, child, s.local, content); err != nil {
			return err
		}
	}
	edit := colabdecoder.ContentEdit{Structured: object{"kind": "work", "action": "subpage.attach", "body": object{"pageId": child}}}
	return p.publishLocked(ctx, f, edit, func(out object) error {
		// The next entry sees exactly the edges committed so far. Drop
		// their cache keys until a fresh catalog confirms content progress.
		if out["state"] == "committed" {
			parent := graph[f.Page]
			parent.children = append(parent.children, child)
			parent.revision = ""
			graph[f.Page] = parent
			if !exists {
				graph[child] = workLinks{}
			}
		}
		out["childPage"] = child
		return reply(out)
	})
}
