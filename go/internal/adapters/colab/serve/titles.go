package serve

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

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
	s.activity.mu.Unlock()
	owners := make(map[string]pageDisplay, len(order))
	for _, i := range order {
		p := &c.Pages[i]
		if known, ok := previous[p.ID]; ok && known.revision == p.Revision {
			owners[p.ID] = known
			p.Summary = known.summary
		}
	}
	var links workGraph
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
				owner, _ := meta["owner"].(object)
				id, _ := owner["id"].(string)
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
				owners[p.ID] = pageDisplay{revision: p.Revision, id: id, summary: p.Summary}
			}
			links = maps.Clone(s.links)
			s.activity.mu.Lock()
			s.activity.pages = owners
			s.activity.mu.Unlock()
		}()
		// The sub-page links fold outside the writer, from the cached graph,
		// so a list read never holds back an edit.
		limited, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
		if g, err := readWorkGraph(limited, s.owner, c, links); err == nil {
			s.activity.mu.Lock()
			s.activity.parents = g.parents()
			s.activity.mu.Unlock()
		}
		cancel()
	}
	// A listed sub-page names its parent and its place there, for the
	// browser's attach rules; the walk stops a loop a writers' race left.
	s.activity.mu.Lock()
	parents := s.activity.parents
	s.activity.mu.Unlock()
	for i := range c.Pages {
		p := &c.Pages[i]
		link, ok := parents[p.ID]
		if !ok || len(p.Summary) == 0 {
			continue
		}
		var summary object
		if json.Unmarshal(p.Summary, &summary) != nil {
			continue
		}
		summary["parent"] = object{"page": link.page, "index": link.index}
		if raw, err := json.Marshal(summary); err == nil {
			p.Summary = raw
		}
	}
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
