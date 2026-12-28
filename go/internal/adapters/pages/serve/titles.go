package serve

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pagedecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pageschema"
)

func displayOf(v *page.View, summary json.RawMessage) pageDisplay {
	meta, _ := v.Content["meta"].(object)
	title, _ := meta["title"].(string)
	id, _ := pageschema.PageOwner(meta)["id"].(string)
	links, err := linksOf(meta)
	if err != nil {
		summary = nil
	}
	order, waiting := factsOf(summary)
	return pageDisplay{revision: v.Revision, id: id, title: spacestore.DisplayTitle(title), links: links, summary: summary, order: order, work: workContentOf(v, waiting)}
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
// to make room for a title. An archived topic's page is in the list only for who
// opens it.
func (s *Server) listed(ctx context.Context, open string) (*pageList, error) {
	var c *spacestore.Catalog
	var projects []spacestore.ListedProject
	var kept map[string]spacestore.KeptStatus
	saw := &sawWork{began: spacestore.WorkTimes{}}
	err := s.owner.Store.Consistent(ctx, s.owner.Key, func(r *spacestore.Reading) (err error) {
		if c, err = r.Catalog(ctx); err != nil {
			return err
		}
		if projects, err = r.Projects(ctx); err != nil {
			return err
		}
		if kept, err = r.WorkStatuses(ctx, c.Pages); err != nil {
			return err
		}
		saw.kept, err = r.WorkTimes(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	c.WithoutTopics(open)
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
	owners := make(map[string]pageDisplay, len(order))
	s.knownDisplays(c, order, owners)
	// A list that starts during a write answers at once with what is kept.
	if s.writer.TryLock() {
		s.writer.Unlock()
		s.readDisplays(ctx, c, order, owners)
	}
	s.activity.mu.Lock()
	seen := maps.Clone(s.activity.rows)
	s.activity.mu.Unlock()
	// status is what the last minute and the content say. An order and a list of
	// sub-pages go by no older page view, as the row of a page alone does.
	status := make(map[string]string, len(order))
	shown := make(map[string]string, len(order))
	decided := map[string]bool{}
	for _, i := range order {
		id := c.Pages[i].ID
		last := kept[id]
		known, read := owners[id]
		var answers []string
		if read {
			answers = known.work.answers(seen)
		}
		if last.State != "" {
			status[id] = last.State
		} else if state := onlyAnswer(answers); read && (state == "done" || len(known.summary) > 0) {
			// Without a summary it is not known whether the page waits for the
			// reader. Whether it is done does not depend on that.
			status[id] = state
		}
		shown[id] = status[id]
		if status[id] == unchecked && isKnown(last.Last) && slices.Contains(answers, last.Last) {
			shown[id] = last.Last
		}
		// An old page view ends no time. It begins one only when it saw this same
		// revision done: the last activity is still the one that a list right after
		// it would have kept. Content that cannot be done ends one, whoever looked.
		decided[id] = isKnown(status[id]) || shown[id] == "done" && last.Same || read && !slices.Contains(answers, "done")
	}
	links := listLinks(c, owners, kept)
	for _, i := range order {
		p := &c.Pages[i]
		if len(p.Summary) == 0 {
			continue
		}
		known := owners[p.ID]
		fields := saw.fields(p, known.work, known.order, shown[p.ID], kept[p.ID].Release, decided[p.ID])
		fields.Parent, fields.Work = links[p.ID].Parent, links[p.ID].Work
		p.Summary = AddWork(p.Summary, fields)
	}
	saw.gone(owners)
	s.stamp(context.WithoutCancel(ctx), c.Token, saw)
	orders := listedOrders(c, projects, owners, status)
	for i := range c.Pages {
		p := &c.Pages[i]
		if !p.Archived && len(p.Summary) == 0 && !owners[p.ID].links.shell {
			p.State, p.StateError = json.RawMessage("null"), pageUnavailable
		}
	}
	list := newPageList(c, projects)
	return list, list.fit(order, orders)
}

// knownDisplays takes what is kept of the listed revisions. Kept displays are
// immutable and there also during a write.
func (s *Server) knownDisplays(c *spacestore.Catalog, order []int, owners map[string]pageDisplay) {
	s.activity.mu.Lock()
	defer s.activity.mu.Unlock()
	for _, i := range order {
		p := &c.Pages[i]
		if known, ok := s.activity.pages[p.ID]; ok && known.revision == p.Revision {
			owners[p.ID] = known
			p.Summary = known.summary
			p.Title = known.title
		}
	}
}

// readDisplays reads the pages that nobody has read at the listed revision. It
// begins none after listWithin, but ends the one it began, also when the caller
// is gone: on a slow computer one page can take longer than that, and a read
// that is cut off keeps nothing, so the next list would start with it again.
// So every list that reads gets at least one page further. Pages that failed
// come last, the longest untried first, and after a slow failure none of them
// is tried for a while: a page that nobody can read slows down few lists.
func (s *Server) readDisplays(ctx context.Context, c *spacestore.Catalog, order []int, owners map[string]pageDisplay) {
	unread := func() []int {
		return slices.DeleteFunc(slices.Clone(order), func(i int) bool {
			p := &c.Pages[i]
			_, known := owners[p.ID]
			return known && p.Title != "" || p.Revision == ""
		})
	}
	if len(unread()) == 0 {
		return
	}
	began := time.Now()
	// One list reads. The others take what it keeps meanwhile.
	for !s.activity.reading.TryLock() {
		if time.Since(began) >= s.listWithin || ctx.Err() != nil {
			s.knownDisplays(c, order, owners)
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	defer s.activity.reading.Unlock()
	s.knownDisplays(c, order, owners)
	missing := unread()
	// Zero for a page that has not failed at this revision.
	failed := func(i int) time.Time {
		if last := s.activity.failed[c.Pages[i].ID]; last.revision == c.Pages[i].Revision {
			return last.at
		}
		return time.Time{}
	}
	if began.Before(s.activity.retry) {
		missing = slices.DeleteFunc(missing, func(i int) bool { return !failed(i).IsZero() })
	}
	slices.SortStableFunc(missing, func(i, j int) int { return failed(i).Compare(failed(j)) })
	for n, i := range missing {
		if n > 0 && (time.Since(began) >= s.listWithin || ctx.Err() != nil) {
			return
		}
		p, start := &c.Pages[i], time.Now()
		if row, ok := s.readDisplay(context.WithoutCancel(ctx), p); ok {
			owners[p.ID] = row
			delete(s.activity.failed, p.ID)
		} else {
			if s.activity.failed == nil {
				s.activity.failed = map[string]failedRead{}
			}
			now := time.Now()
			s.activity.failed[p.ID] = failedRead{p.Revision, now}
			if now.Sub(start) >= s.listWithin {
				s.activity.retry = now.Add(retryAfter)
			}
		}
	}
}

// readDisplay reads one listed page and keeps its title and summary. It reads
// without the write lock, so a write never waits for a list.
func (s *Server) readDisplay(ctx context.Context, p *spacestore.CatalogPage) (pageDisplay, bool) {
	ctx, cancel := context.WithTimeout(ctx, 2*pagedecoder.Deadline)
	defer cancel()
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
func (s *Server) recordDisplay(ctx context.Context, p *spacestore.CatalogPage, v *page.View) (pageDisplay, bool) {
	none := pageDisplay{}
	if v.Revision != p.Revision {
		return none, false
	}
	for wait := time.Now(); !s.writer.TryLock(); time.Sleep(5 * time.Millisecond) {
		if time.Since(wait) >= s.listWithin || ctx.Err() != nil {
			return none, false
		}
	}
	defer s.writer.Unlock()
	if now, err := s.owner.Store.PageRevision(ctx, s.owner.Key, p.ID); err != nil || now != p.Revision {
		return none, false
	}
	s.rememberTopics(p.ID, v)
	meta, _ := v.Content["meta"].(object)
	title, _ := meta["title"].(string)
	todos := v.TodoIDs()
	if p.Title == "" {
		if s.owner.Store.RecordDisplay(ctx, *p, title, todos) != nil {
			return none, false
		}
		p.Title = spacestore.DisplayTitle(title)
	}
	if meta["pageType"] == "blocks" {
		states, err := s.owner.QuestionStates(ctx, v, true)
		if err != nil {
			return none, false
		}
		open := openQuestions(v, states)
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
// A child counts by its manual state, unless a page view kept a status that is known.
func listLinks(c *spacestore.Catalog, owners map[string]pageDisplay, kept map[string]spacestore.KeptStatus) map[string]WorkFields {
	graph := make(workGraph, len(owners))
	for id, display := range owners {
		graph[id] = display.links
	}
	archived := map[string]bool{}
	for _, row := range c.Pages {
		archived[row.ID] = row.Archived
	}
	done := func(id string) bool {
		if state := kept[id].State; state != "" && state != "unknown" {
			return state == "done"
		}
		return graph[id].state == "done"
	}
	links := map[string]WorkFields{}
	for id, parent := range graph.parents() {
		links[id] = WorkFields{Parent: object{"page": parent.page, "index": parent.index}}
	}
	for id, page := range graph {
		total, complete := 0, 0
		for _, child := range page.children {
			if child := child.(string); !archived[child] {
				total++
				if done(child) {
					complete++
				}
			}
		}
		if total > 0 {
			stage := "in-progress"
			if total == complete {
				stage = "done"
			}
			fields := links[id]
			fields.Work = object{"stage": stage, "total": total, "done": complete}
			links[id] = fields
		}
	}
	return links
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
	Current  spacestore.ProjectOrder `json:"current"`
	Details  []object                `json:"details,omitempty"`
	Conflict bool                    `json:"conflict"`
}

const orderPath = local + "work-order"

// WorkOrder takes the offline owner lock or delegates once to its holder.
func WorkOrder(ctx context.Context, root, exe string, req OrderRequest) (OrderReply, error) {
	var reply OrderReply
	s, err := openOwner(ctx, root, exe, false)
	if errors.Is(err, spacestore.ErrAlreadyServing) {
		raw, err := json.Marshal(req)
		if err != nil {
			return reply, err
		}
		code, data, err := Post(ctx, root, orderPath, raw)
		if err != nil {
			return reply, err
		}
		switch code {
		case 200:
			if strict(data, &reply) == nil && reply.Current.Items != nil {
				return reply, nil
			}
		case 400:
			return reply, spacestore.ErrInvalid
		case 404:
			var e struct {
				Code string `json:"code"`
			}
			if strict(data, &e) == nil {
				for _, reason := range []error{spacestore.ErrProjectNotFound, spacestore.ErrWorkItemNotFound} {
					if e.Code == reason.Error() {
						return reply, reason
					}
				}
			}
		case 413:
			return reply, spacestore.ErrCapacity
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

// add says which of the page's items are still open: the page itself, and its
// to-dos that have a number.
func (members orderMembers) add(row spacestore.CatalogPage, title string, facts OrderFacts, keys []string) {
	if !facts.Completed {
		members[row.ID] = object{"id": row.ID, "number": row.WorkNumber, "title": title}
	}
	if len(facts.Todos) >= 64 {
		for _, key := range keys {
			if key != row.ID {
				members[key] = nil
			}
		}
	}
	for _, todo := range facts.Todos {
		key := row.ID + ":" + todo.ID
		delete(members, key)
		if !todo.Checked && todo.Number != "" {
			members[key] = object{"id": key, "number": todo.Number, "title": todo.Text}
		}
	}
}

func (members orderMembers) visible(order spacestore.ProjectOrder) spacestore.ProjectOrder {
	order.Items = slices.DeleteFunc(slices.Clone(order.Items), func(id string) bool { return members[id] == nil })
	return order
}

func (members orderMembers) move(previous []string, req OrderRequest) ([]string, error) {
	if members[req.Item] == nil {
		return nil, spacestore.ErrInvalid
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
			return nil, spacestore.ErrInvalid
		}
		keys = slices.Insert(keys, at, req.Item)
	case "unrank":
	default:
		return nil, spacestore.ErrInvalid
	}
	return keys, nil
}

func (s *Server) workOrder(ctx context.Context, req OrderRequest, live bool) (OrderReply, error) {
	var reply OrderReply
	if req.Revision < 0 || req.Revision > 9_007_199_254_740_991 || (req.Position == "") != (req.Item == "") || (req.Position == "before") != (req.Before != "") {
		return reply, spacestore.ErrInvalid
	}
	s.writer.Lock()
	defer s.writer.Unlock()
	store := s.owner.Store
	order, err := store.ProjectOrder(ctx, req.Project)
	if err != nil {
		return reply, err
	}
	for _, operand := range []*string{&req.Item, &req.Before} {
		if *operand != "" {
			*operand, err = store.NumberedItem(ctx, *operand)
			if err != nil {
				return reply, err
			}
		}
	}
	members, err := s.orderMembers(ctx, req.Project, append(slices.Clone(order.Items), req.Item, req.Before), live)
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
	reply.Current = members.visible(spacestore.ProjectOrder{Revision: order.Revision + 1, Items: next})
	return reply, nil
}

func (s *Server) orderMembers(ctx context.Context, project string, ids []string, live bool) (orderMembers, error) {
	needed := orderKeys(ids)
	members := orderMembers{}
	if len(needed) == 0 {
		return members, nil
	}
	catalog, err := s.Catalog(ctx)
	if err != nil {
		return nil, err
	}
	for _, row := range catalog.Pages {
		keys := needed[row.ID]
		if len(keys) == 0 || row.Archived || !slices.Contains(row.Projects, project) {
			continue
		}
		v, err := s.owner.Read(ctx, row.ID)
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
				return nil, err
			}
		}
		facts, err := FactsOfOrder(ctx, s.owner, v, row)
		if err != nil {
			return nil, err
		}
		members.add(row, spacestore.DisplayTitle(title), facts, keys)
	}
	return members, ctx.Err()
}
