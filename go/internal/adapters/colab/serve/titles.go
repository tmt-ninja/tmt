package serve

import (
	"cmp"
	"context"
	"encoding/json"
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
	if s.writer.TryLock() {
		func() {
			defer s.writer.Unlock()
			limited, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
			defer cancel()
			owners := make(map[string]pageOwner, len(order))
			for _, i := range order {
				p := c.Pages[i]
				if known, ok := s.activity.pages[p.ID]; ok && known.revision == p.ContentRevision {
					owners[p.ID] = known
				}
			}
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
				owners[p.ID] = pageOwner{revision: p.ContentRevision, id: id}
				if p.Title != "" {
					continue
				}
				title, _ := meta["title"].(string)
				if s.owner.Store.RecordDisplay(limited, *p, title, v.TodoIDs()) == nil {
					p.Title = colabstore.DisplayTitle(title)
				}
			}
			s.activity.mu.Lock()
			s.activity.pages = owners
			s.activity.mu.Unlock()
		}()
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
