package serve

import (
	"context"
	"encoding/json"
	"time"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

// displayFormat names what the summary code makes of a page. Raise it whenever
// a stored row would hold something else for the same page: rows of another
// format do not open, so every page is read once more. A test holds the rows of
// fixed pages against the format.
const displayFormat = "1"

// storedDisplay is the body of a stored row: everything pageDisplay learned
// from reading the page at one revision. What can change without a new
// revision stays out and is worked out for each list: the parent, sub-page
// progress, computed status, sharing and projects.
type storedDisplay struct {
	Title     string          `json:"title,omitempty"`
	Owner     string          `json:"owner,omitempty"`
	State     string          `json:"state,omitempty"`
	Children  []any           `json:"children,omitempty"`
	Legacy    bool            `json:"legacy,omitempty"`
	Shell     bool            `json:"shell,omitempty"`
	Blocks    bool            `json:"blocks,omitempty"`
	Questions bool            `json:"questions,omitempty"`
	Sections  map[string]int  `json:"sections,omitempty"`
	Summary   json.RawMessage `json:"summary,omitempty"`
}

func (d pageDisplay) stored() storedDisplay {
	return storedDisplay{Title: d.title, Owner: d.id, State: d.links.state, Children: d.links.children, Legacy: d.links.legacy, Shell: d.links.shell,
		Blocks: d.blocks, Questions: d.questions, Sections: d.sections, Summary: d.summary}
}

func (r storedDisplay) display(revision string) pageDisplay {
	return pageDisplay{revision: revision, id: r.Owner, title: r.Title, summary: r.Summary, blocks: r.Blocks, questions: r.Questions, sections: r.Sections, kept: true,
		links: workLinks{state: r.State, children: r.Children, legacy: r.Legacy, shell: r.Shell}}
}

// storedDisplays reads the rows of pages whose display is not in memory.
func storedDisplays(ctx context.Context, o *page.Owner, pages []colabstore.CatalogPage) map[string]pageDisplay {
	return openDisplays(pages, o.Store.Displays(ctx, o.Key, displayFormat, pages))
}

func openDisplays(pages []colabstore.CatalogPage, bodies map[string][]byte) map[string]pageDisplay {
	found := map[string]pageDisplay{}
	revisions := make(map[string]string, len(pages))
	for _, p := range pages {
		revisions[p.ID] = p.Revision
	}
	for id, body := range bodies {
		var row storedDisplay
		if strict(body, &row) == nil && validChildren(row.Children) {
			found[id] = row.display(revisions[id])
		}
	}
	return found
}

func validChildren(children []any) bool {
	for _, child := range children {
		if _, ok := child.(string); !ok {
			return false
		}
	}
	return true
}

// keepDisplays stores what the list learned. It is an optimization: a store
// that is busy or refuses leaves the rows for a later list.
func (s *Server) keepDisplays(ctx context.Context, rows map[string]pageDisplay) {
	var displays []colabstore.PageDisplay
	for id, row := range rows {
		if row.kept || row.partial || row.revision == "" {
			continue
		}
		body, err := json.Marshal(row.stored())
		if err != nil {
			continue
		}
		displays = append(displays, colabstore.PageDisplay{Page: id, Revision: row.revision, Body: body})
	}
	limited, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	settled, err := s.owner.Store.KeepDisplays(limited, s.owner.Key, displayFormat, displays)
	if err != nil {
		return
	}
	s.activity.mu.Lock()
	defer s.activity.mu.Unlock()
	for _, id := range settled {
		if row, ok := s.activity.pages[id]; ok && row.revision == rows[id].revision {
			row.kept = true
			s.activity.pages[id] = row
		}
	}
}

// ListRow is what a command's page list needs of one page.
type ListRow struct {
	// Meta holds only the title, type and state.
	Meta    object
	Summary json.RawMessage
}

// ListRows are the pages whose stored row spares a command the page read. Each
// equals what ListSummary makes of the page itself.
func ListRows(ctx context.Context, o *page.Owner, catalog *colabstore.Catalog) map[string]ListRow {
	out := map[string]ListRow{}
	for id, d := range storedDisplays(ctx, o, catalog.Pages) {
		meta := object{"title": d.title}
		if d.links.shell {
			meta["pageType"] = "shell"
		}
		if d.links.state != "" {
			meta["pageState"] = d.links.state
		}
		summary, ok := d.commandSummary()
		if ok {
			out[id] = ListRow{Meta: meta, Summary: summary}
		}
	}
	return out
}

func (d pageDisplay) commandSummary() (json.RawMessage, bool) {
	if !d.blocks {
		if d.sections == nil {
			return nil, true
		}
		raw, err := json.Marshal(object{"sectionProgress": d.sections})
		return raw, err == nil
	}
	if d.questions {
		return nil, true
	}
	var row object
	if json.Unmarshal(d.summary, &row) != nil {
		return nil, false
	}
	// A command issues no work numbers, so its row names none.
	todos, _ := row["todos"].([]any)
	for _, item := range todos {
		if todo, ok := item.(object); ok {
			delete(todo, "number")
		}
	}
	raw, err := json.Marshal(row)
	return raw, err == nil
}
