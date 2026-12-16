package serve

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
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
	if s.writer.TryLock() {
		func() {
			defer s.writer.Unlock()
			limited, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
			defer cancel()
			for _, i := range order {
				p := &c.Pages[i]
				if limited.Err() != nil {
					break
				}
				if _, known := owners[p.ID]; known && p.Title != "" || p.Revision == "" {
					continue
				}
				v, e := s.owner.Read(limited, p.ID)
				if e != nil || v.Revision != p.Revision {
					continue
				}
				meta, _ := v.Content["meta"].(object)
				title, _ := meta["title"].(string)
				todos := v.TodoIDs()
				if p.Title == "" {
					if s.owner.Store.RecordDisplay(limited, *p, title, todos) != nil {
						continue
					}
					p.Title = colabstore.DisplayTitle(title)
				}
				if meta["pageType"] == "blocks" {
					states, err := s.owner.QuestionStates(limited, v, true)
					if err != nil {
						continue
					}
					open := openQuestions(states)
					numbers := map[string]string{}
					if len(todos) > 0 {
						var err error
						numbers, err = s.owner.Store.TodoNumbers(limited, s.owner.Key, p.ID, todos)
						if err != nil {
							continue
						}
					}
					p.Summary = blockSummary(v, todos, numbers, &open)
				} else if _, shell := meta["shell"]; !shell {
					// An explicit registry owns the answer count.
					var states []any
					if registry, _ := meta["questions"].([]any); len(registry) > 0 {
						if states, err := s.owner.QuestionStates(limited, v, true); err == nil {
							p.Summary = htmlSummary(v, states)
						}
					} else {
						p.Summary = htmlSummary(v, states)
					}
				}
				row := displayOf(v, p.Summary)
				p.Summary = row.summary
				owners[p.ID] = row
				s.rememberDisplay(p.ID, row)
			}
		}()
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
