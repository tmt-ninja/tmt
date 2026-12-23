package serve

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

func displayOf(v *page.View, summary json.RawMessage) pageDisplay {
	meta, _ := v.Content["meta"].(object)
	title, _ := meta["title"].(string)
	owner, _ := meta["owner"].(object)
	id, _ := owner["id"].(string)
	links, err := linksOf(meta)
	if err != nil {
		summary = nil
	}
	return pageDisplay{revision: v.Revision, id: id, title: colabstore.DisplayTitle(title), links: links, summary: summary}
}

// The writer already folded the committed HTML for compaction. Keep its
// display at that exact revision so a burst of saves needs no list-time
// refold. Pages with bound answers still go through the question owner.
func (s *Server) rememberHTML(id string, v *page.View) {
	meta, _ := v.Content["meta"].(object)
	if meta["pageType"] != nil || hasQuestions(v) {
		return
	}
	summary := htmlSummary(v, nil)
	row := displayOf(v, summary)
	if len(row.summary) == 0 {
		return
	}
	s.rememberDisplay(id, row)
}

func (s *Server) rememberDisplay(id string, row pageDisplay) {
	s.activity.mu.Lock()
	defer s.activity.mu.Unlock()
	if s.activity.pages == nil {
		s.activity.pages = map[string]pageDisplay{}
	}
	s.activity.pages[id] = row
}

// List misses use only a verified fold at the listed revision. Never wait
// behind an admitted edit for optional display data or omit a catalog row
// to make room for a title.
func (s *Server) listed(ctx context.Context) (*colabstore.Catalog, error) {
	c, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	order := make([]int, 0, len(c.Pages))
	for i, p := range c.Pages {
		if !p.Archived {
			order = append(order, i)
		}
	}
	updated := func(i int) int64 {
		if at := c.Pages[i].Updated; at != nil {
			return *at
		}
		return 0
	}
	slices.SortFunc(order, func(i, j int) int {
		return cmp.Or(cmp.Compare(updated(j), updated(i)), cmp.Compare(c.Pages[i].ID, c.Pages[j].ID))
	})
	// Cached displays are immutable and available even during a write.
	s.activity.mu.Lock()
	previous := s.activity.pages
	owners := make(map[string]pageDisplay, len(order))
	for _, i := range order {
		p := &c.Pages[i]
		if known, ok := previous[p.ID]; ok && known.revision == p.Revision {
			owners[p.ID] = known
			p.Summary = known.summary
			p.Title = known.title
		}
	}
	s.activity.mu.Unlock()
	// A list that starts during a write answers at once with what is kept.
	if s.writer.TryLock() {
		s.writer.Unlock()
		limited, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		for _, i := range order {
			p := &c.Pages[i]
			if _, known := owners[p.ID]; known && p.Title != "" || p.Revision == "" {
				continue
			}
			if limited.Err() != nil {
				break
			}
			if row, ok := s.readDisplay(limited, p); ok {
				owners[p.ID] = row
			}
		}
		cancel()
	}
	s.addListLinks(ctx, c, owners)
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, err
	}
	size := len(raw)
	for _, i := range slices.Backward(order) {
		if size <= 2<<20 {
			break
		}
		if summary := c.Pages[i].Summary; len(summary) > 0 {
			size -= len(summary) + len(`,"summary":`)
			c.Pages[i].Summary = nil
			if size <= 2<<20 {
				break
			}
		}
		if title := c.Pages[i].Title; title != "" {
			b, _ := json.Marshal(title)
			size -= len(b) + len(`,"title":`)
			c.Pages[i].Title = ""
		}
	}
	if size > 2<<20 {
		return nil, colabstore.ErrCapacity
	}
	return c, nil
}

// readDisplay reads one listed page and keeps its title and summary. It reads
// without the write lock, so a write never waits for a list.
func (s *Server) readDisplay(ctx context.Context, p *colabstore.CatalogPage) (pageDisplay, bool) {
	v, err := s.owner.Read(ctx, p.ID)
	if err != nil {
		return pageDisplay{}, false
	}
	return s.recordDisplay(ctx, p, v)
}

// recordDisplay keeps a read page's title and summary. It takes the write lock
// for this one page and then checks that the page still has the listed
// revision: a page written since is left out, so its row never mixes two
// revisions and the row its save kept is not replaced by an older one.
func (s *Server) recordDisplay(ctx context.Context, p *colabstore.CatalogPage, v *page.View) (pageDisplay, bool) {
	none := pageDisplay{}
	if v.Revision != p.Revision {
		return none, false
	}
	for !s.writer.TryLock() {
		select {
		case <-ctx.Done():
			return none, false
		case <-time.After(5 * time.Millisecond):
		}
	}
	defer s.writer.Unlock()
	if now, err := s.owner.Store.PageRevision(ctx, s.owner.Key, p.ID); err != nil || now != p.Revision {
		return none, false
	}
	meta, _ := v.Content["meta"].(object)
	title, _ := meta["title"].(string)
	todos := v.TodoIDs()
	if p.Title == "" {
		if s.owner.Store.RecordDisplay(ctx, *p, title, todos) != nil {
			return none, false
		}
		p.Title = colabstore.DisplayTitle(title)
	}
	if meta["pageType"] == "blocks" {
		states, err := s.owner.QuestionStates(ctx, v, true)
		if err != nil {
			return none, false
		}
		open := openQuestions(states)
		numbers := map[string]string{}
		if len(todos) > 0 {
			if numbers, err = s.owner.Store.TodoNumbers(ctx, s.owner.Key, p.ID, todos); err != nil {
				return none, false
			}
		}
		p.Summary = blockSummary(v, todos, numbers, &open)
	} else if _, shell := meta["shell"]; !shell {
		// An explicit registry owns the answer count.
		var states []any
		if registry, _ := meta["questions"].([]any); len(registry) > 0 {
			if states, err := s.owner.QuestionStates(ctx, v, true); err == nil {
				p.Summary = htmlSummary(v, states)
			}
		} else {
			p.Summary = htmlSummary(v, states)
		}
	}
	row := displayOf(v, p.Summary)
	p.Summary = row.summary
	s.rememberDisplay(p.ID, row)
	return row, true
}

// A live edit can reach the browser before another page list is requested.
// Issue labels only from the verified fold, in page order, never from the
// request's block IDs or their order. RecordDisplay rechecks the fingerprint.
func (s *Server) todoNumbers(ctx context.Context, id string, ids []string) (map[string]string, error) {
	numbers, err := s.owner.Store.TodoNumbers(ctx, s.owner.Key, id, ids)
	if err != nil || len(numbers) == len(ids) || !s.writer.TryLock() {
		return numbers, err
	}
	defer s.writer.Unlock()
	catalog, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range catalog.Pages {
		if row.ID != id || row.Archived {
			continue
		}
		v, err := s.owner.Read(ctx, id)
		if err != nil {
			return nil, err
		}
		if v.Revision != row.Revision {
			return numbers, nil
		}
		todos := v.TodoIDs()
		requested := make(map[string]bool, len(ids))
		for _, id := range ids {
			requested[id] = true
		}
		for _, todo := range todos {
			if !requested[todo] || numbers[todo] != "" {
				continue
			}
			meta, _ := v.Content["meta"].(object)
			title, _ := meta["title"].(string)
			if err := s.owner.Store.RecordDisplay(ctx, row, title, todos); err != nil {
				return nil, err
			}
			return s.owner.Store.TodoNumbers(ctx, s.owner.Key, id, ids)
		}
		break
	}
	return numbers, nil
}

// Derive both directions from the same fresh folds. A missing child
// summary still counts toward total, so a partial list cannot look complete.
func (s *Server) addListLinks(ctx context.Context, c *colabstore.Catalog, owners map[string]pageDisplay) {
	graph := make(workGraph, len(owners))
	for id, display := range owners {
		graph[id] = display.links
	}
	parents := graph.parents()
	archived := map[string]bool{}
	done := map[string]bool{}
	for _, row := range c.Pages {
		if row.Archived {
			archived[row.ID] = true
			continue
		}
		if _, ok := parents[row.ID]; !ok {
			continue
		}
		done[row.ID] = graph[row.ID].state == "done"
		var status struct{ State string }
		if s.owner.Store.LoadWorkStatus(ctx, &row) == nil && json.Unmarshal(row.ComputedStatus, &status) == nil && status.State != "unknown" {
			done[row.ID] = status.State == "done"
		}
	}
	for i := range c.Pages {
		p := &c.Pages[i]
		parent, linked := parents[p.ID]
		children := graph[p.ID].children
		if len(p.Summary) == 0 || !linked && len(children) == 0 {
			continue
		}
		var summary object
		if json.Unmarshal(p.Summary, &summary) != nil {
			continue
		}
		if linked {
			summary["parent"] = object{"page": parent.page, "index": parent.index}
		}
		total, complete := 0, 0
		for _, child := range children {
			id := child.(string)
			if archived[id] {
				continue
			}
			total++
			if done[id] {
				complete++
			}
		}
		if total > 0 {
			stage := "in-progress"
			if total == complete {
				stage = "done"
			}
			summary["work"] = object{"stage": stage, "total": total, "done": complete}
		}
		if raw, err := json.Marshal(summary); err == nil {
			p.Summary = raw
		}
	}
}

// OrderRequest names an owner-local project ranking. A read has no item
// or position. Move selectors are either issued numbers or their item IDs.
type OrderRequest struct {
	Project  string `json:"project"`
	Item     string `json:"item"`
	Position string `json:"position"`
	Before   string `json:"before"`
	Revision int64  `json:"revision"`
}

type OrderReply struct {
	Current  colabstore.ProjectOrder `json:"current"`
	Details  []object                `json:"details,omitempty"`
	Conflict bool                    `json:"conflict"`
}

const orderPath = local + "work-order"

// WorkOrder takes the offline owner lock or delegates once to its holder. A
// read takes no lock: it asks the serve, or reads the store when none answers.
func WorkOrder(ctx context.Context, root, exe string, req OrderRequest) (OrderReply, error) {
	var reply OrderReply
	read := req.Item == "" && req.Position == ""
	var s *Server
	var err error
	if !read {
		s, err = openOwner(ctx, root, exe, false)
	}
	if read || errors.Is(err, colabstore.ErrAlreadyServing) {
		raw, err := json.Marshal(req)
		if err != nil {
			return reply, err
		}
		code, data, err := Post(ctx, root, orderPath, raw)
		if read && errors.Is(err, ErrNotServing) {
			err = ReadLocal(ctx, root, exe, func(o *page.Owner) error {
				reply, err = (&Server{owner: o}).workOrder(ctx, req, false)
				return err
			})
			return reply, err
		}
		if err != nil {
			return reply, err
		}
		switch code {
		case 200:
			if strict(data, &reply) == nil && reply.Current.Items != nil {
				return reply, nil
			}
		case 400:
			return reply, colabstore.ErrInvalid
		case 404:
			var e struct {
				Code string `json:"code"`
			}
			if strict(data, &e) == nil {
				for _, reason := range []error{colabstore.ErrProjectNotFound, colabstore.ErrWorkItemNotFound} {
					if e.Code == reason.Error() {
						return reply, reason
					}
				}
			}
		case 413:
			return reply, colabstore.ErrCapacity
		}
		return reply, ErrUnavailable
	}
	if err != nil {
		return reply, err
	}
	defer s.release()
	return s.workOrder(ctx, req, false)
}

// A known key with no detail is temporarily unavailable. Hide it without
// discarding its rank. A missing key is confirmed gone from this project.
type orderMembers map[string]object

func (members orderMembers) visible(order colabstore.ProjectOrder) colabstore.ProjectOrder {
	order.Items = slices.DeleteFunc(slices.Clone(order.Items), func(id string) bool { return members[id] == nil })
	return order
}

func (members orderMembers) move(previous []string, req OrderRequest) ([]string, error) {
	if members[req.Item] == nil {
		return nil, colabstore.ErrInvalid
	}
	if req.Position == "before" && req.Item == req.Before && slices.Contains(previous, req.Item) {
		return previous, nil
	}
	keys := make([]string, 0, len(previous)+1)
	for _, id := range previous {
		if _, keep := members[id]; keep && id != req.Item {
			keys = append(keys, id)
		}
	}
	switch req.Position {
	case "last":
		keys = append(keys, req.Item)
	case "before":
		at := slices.Index(keys, req.Before)
		if at < 0 || members[req.Before] == nil {
			return nil, colabstore.ErrInvalid
		}
		keys = slices.Insert(keys, at, req.Item)
	case "unrank":
	default:
		return nil, colabstore.ErrInvalid
	}
	return keys, nil
}

func (s *Server) workOrder(ctx context.Context, req OrderRequest, live bool) (OrderReply, error) {
	var reply OrderReply
	if req.Revision < 0 || req.Revision > 9_007_199_254_740_991 || (req.Position == "") != (req.Item == "") || (req.Position == "before") != (req.Before != "") {
		return reply, colabstore.ErrInvalid
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	store := s.owner.Store
	var err error
	for _, operand := range []*string{&req.Item, &req.Before} {
		if *operand != "" {
			*operand, err = store.NumberedItem(ctx, *operand)
			if err != nil {
				return reply, err
			}
		}
	}
	order, members, err := s.orderMembers(ctx, req.Project, []string{req.Item, req.Before}, live)
	if err != nil {
		return reply, err
	}
	reply.Current = members.visible(order)
	if req.Item == "" {
		for _, id := range reply.Current.Items {
			reply.Details = append(reply.Details, members[id])
		}
		return reply, nil
	}
	if req.Revision != order.Revision {
		reply.Conflict = true
		return reply, nil
	}
	next, err := members.move(order.Items, req)
	if err != nil || slices.Equal(next, order.Items) {
		return reply, err
	}
	if err := store.SaveProjectOrder(ctx, req.Project, order.Revision, next); err != nil {
		return reply, err
	}
	reply.Current = members.visible(colabstore.ProjectOrder{Revision: order.Revision + 1, Items: next})
	return reply, nil
}

// orderMembers reads the project's ranking and what it may show: the ranked
// items and those a move names.
func (s *Server) orderMembers(ctx context.Context, project string, operands []string, live bool) (colabstore.ProjectOrder, orderMembers, error) {
	needed := map[string][]string{}
	need := func(ids []string) {
		for _, id := range ids {
			if id != "" {
				page, _, _ := strings.Cut(id, ":")
				needed[page] = append(needed[page], id)
			}
		}
	}
	need(operands)
	ranked := func(row colabstore.CatalogPage) bool {
		return len(needed[row.ID]) > 0 && !row.Archived && slices.Contains(row.Projects, project)
	}
	var order colabstore.ProjectOrder
	var catalog *colabstore.Catalog
	var view func(string) (*page.View, error)
	var err error
	if s.owner.Pages == nil {
		// Without a page store all of it is one state of space.db.
		var reads map[string]colabstore.PageRead
		order, catalog, reads, err = s.owner.Store.OrderSnapshots(ctx, s.owner.Key, project, func(order colabstore.ProjectOrder, c *colabstore.Catalog) []string {
			need(order.Items)
			var ids []string
			for _, row := range c.Pages {
				if ranked(row) {
					ids = append(ids, row.ID)
				}
			}
			return ids
		})
		view = func(id string) (*page.View, error) {
			if reads[id].Err != nil {
				return nil, reads[id].Err
			}
			return s.owner.Fold(ctx, reads[id].Snapshot)
		}
	} else {
		if order, err = s.owner.Store.ProjectOrder(ctx, project); err == nil {
			need(order.Items)
			catalog, err = s.Catalog(ctx)
		}
		view = func(id string) (*page.View, error) { return s.owner.Read(ctx, id) }
	}
	if err != nil {
		return order, nil, err
	}
	members := orderMembers{}
	for _, row := range catalog.Pages {
		keys := needed[row.ID]
		if !ranked(row) {
			continue
		}
		v, err := view(row.ID)
		if err != nil || v.Revision != row.Revision {
			for _, key := range keys {
				members[key] = nil
			}
			continue
		}
		meta, _ := v.Content["meta"].(object)
		title, _ := meta["title"].(string)
		if live {
			if err := s.owner.Store.LoadWorkStatus(ctx, &row); err != nil {
				return order, nil, err
			}
		}
		if !orderCompleted(v, row.ComputedStatus) {
			members[row.ID] = object{"id": row.ID, "number": row.WorkNumber, "title": colabstore.DisplayTitle(title)}
		}
		todos := v.TodoIDs()
		if len(todos) == 0 {
			continue
		}
		numbers, err := s.owner.Store.TodoNumbers(ctx, s.owner.Key, row.ID, todos)
		if err != nil {
			return order, nil, err
		}
		shown, _ := blockActivity(v, todos, numbers, 0)["todos"].([]object)
		if len(shown) >= 64 {
			for _, key := range keys {
				if key != row.ID {
					members[key] = nil
				}
			}
		}
		for _, todo := range shown {
			key := row.ID + ":" + todo["id"].(string)
			delete(members, key)
			if todo["checked"] != true && todo["number"] != nil {
				members[key] = object{"id": key, "number": todo["number"], "title": todo["text"]}
			}
		}
	}
	return order, members, ctx.Err()
}
