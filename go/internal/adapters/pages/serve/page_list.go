package serve

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
)

// listBytes is the most a page list may take. The browser reads no longer one.
const listBytes = 2 << 20

const pageUnavailable = "page-unavailable"

// pageList is the owner's answer to GET /api/pages. What it says beside the
// catalog is the owner's alone, and gives way when it does not fit.
type pageList struct {
	*spacestore.Catalog
	Prefixes map[string]projectPrefix `json:"projectPrefixes,omitzero"`
	ProjectOrders
}

type projectPrefix struct {
	Prefix string `json:"prefix"`
	Issued bool   `json:"issued"`
}

// ProjectOrders is each project's order of work, and the names of those whose
// whole order did not fit.
type ProjectOrders struct {
	Orders  map[string]spacestore.ProjectOrder `json:"projectOrders,omitzero"`
	Omitted []string                           `json:"projectOrdersOmitted,omitzero"`
}

// OmitOrders names every order as left out. Its size is what Fit starts from.
func OmitOrders(orders map[string]spacestore.ProjectOrder) ProjectOrders {
	names := make([]string, 0, len(orders))
	for name := range orders {
		names = append(names, name)
	}
	slices.Sort(names)
	return ProjectOrders{Orders: map[string]spacestore.ProjectOrder{}, Omitted: names}
}

// Fit takes in each whole order, by project name, that a list of this size has room for.
func (o *ProjectOrders) Fit(orders map[string]spacestore.ProjectOrder, size int) error {
	left := []string{}
	for _, name := range o.Omitted {
		raw, err := json.Marshal(orders[name])
		if err != nil {
			return err
		}
		// The name moves over from the omitted ones. A colon and a comma are new.
		if cost := len(raw) + 2; size+cost <= listBytes {
			o.Orders[name] = orders[name]
			size += cost
		} else {
			left = append(left, name)
		}
	}
	o.Omitted = left
	return nil
}

func newPageList(c *spacestore.Catalog, projects []spacestore.ListedProject) *pageList {
	list := &pageList{Catalog: c, Prefixes: map[string]projectPrefix{}}
	repositories := map[string]string{}
	for _, p := range projects {
		list.Prefixes[p.Name] = projectPrefix{p.Prefix, p.Issued}
		repositories[p.Name] = p.Repository
	}
	for i := range c.Pages {
		for _, name := range c.Pages[i].Projects { // by name
			if repository := repositories[name]; repository != "" {
				c.Pages[i].Repository = repository
				break
			}
		}
	}
	return list
}

// fit makes the list small enough: whole orders give way first, then the
// repositories, then summaries and titles. order names the active pages, newest first.
func (l *pageList) fit(order []int, orders map[string]spacestore.ProjectOrder) error {
	l.ProjectOrders = OmitOrders(orders)
	raw, err := json.Marshal(l)
	if err != nil {
		return err
	}
	size := len(raw)
	pages := l.Pages
	oldest := make([]int, 0, len(pages))
	for i := range pages {
		if pages[i].Archived {
			oldest = append(oldest, i)
		}
	}
	for _, i := range slices.Backward(order) {
		oldest = append(oldest, i)
	}
	for _, i := range oldest {
		if size <= listBytes {
			break
		}
		if repository := pages[i].Repository; repository != "" {
			size -= len(repository) + len(`,"ticketRepository":""`)
			pages[i].Repository = ""
		}
	}
	for _, i := range slices.Backward(order) {
		if size <= listBytes {
			break
		}
		if summary := pages[i].Summary; len(summary) > 0 {
			size += len(`,"state":null,"stateError":"`+pageUnavailable+`"`) - len(summary) - len(`,"summary":`)
			pages[i].Summary = nil
			pages[i].State, pages[i].StateError = json.RawMessage("null"), pageUnavailable
			if size <= listBytes {
				break
			}
		}
		if title := pages[i].Title; title != "" {
			b, _ := json.Marshal(title)
			size -= len(b) + len(`,"title":`)
			pages[i].Title = ""
		}
	}
	if size <= listBytes {
		return l.Fit(orders, size)
	}
	// Only the plain catalog is left to send. Nothing beside it refuses the list.
	l.Prefixes, l.ProjectOrders = nil, ProjectOrders{}
	for i := range pages {
		pages[i].State, pages[i].StateError = nil, ""
	}
	if raw, err = json.Marshal(l); err != nil {
		return err
	}
	if len(raw) > listBytes {
		return spacestore.ErrCapacity
	}
	return nil
}

// OrderFacts is what a page's content says of its items in an order of work.
type OrderFacts struct {
	Completed bool
	Todos     []orderTodo // the first 64, as a summary shows them
}

type orderTodo struct {
	ID, Number, Text string
	Checked          bool
}

// factsOf takes them from a page that was read and the summary made of it.
func factsOf(v *page.View, summary json.RawMessage) OrderFacts {
	var shown struct{ Todos []orderTodo }
	if len(summary) > 0 && json.Unmarshal(summary, &shown) != nil {
		shown.Todos = nil
	}
	for i := range shown.Todos {
		shown.Todos[i].Text = "" // the summary keeps it
	}
	return OrderFacts{foldCompleted(v), shown.Todos}
}

// FactsOfOrder takes them from a read page and what is kept of its status.
func FactsOfOrder(ctx context.Context, o *page.Owner, v *page.View, row spacestore.CatalogPage) (OrderFacts, error) {
	facts := OrderFacts{Completed: orderCompleted(v, row.ComputedStatus)}
	todos := v.TodoIDs()
	if len(todos) == 0 {
		return facts, nil
	}
	numbers, err := o.Store.TodoNumbers(ctx, o.Key, row.ID, todos)
	if err != nil {
		return facts, err
	}
	shown, _ := blockActivity(v, todos, numbers, 0)["todos"].([]object)
	for _, todo := range shown {
		facts.Todos = append(facts.Todos, orderTodo{str(todo["id"]), str(todo["number"]), str(todo["text"]), todo["checked"] == true})
	}
	return facts, nil
}

// orderKeys sorts the items of an order by the page they are on.
func orderKeys(ids []string) map[string][]string {
	keys := map[string][]string{}
	for _, id := range ids {
		if id != "" {
			page, _, _ := strings.Cut(id, ":")
			keys[page] = append(keys[page], id)
		}
	}
	return keys
}

// OrderedKeys is orderKeys for the orders of all projects.
func OrderedKeys(projects []spacestore.ListedProject) map[string][]string {
	var ids []string
	for _, p := range projects {
		if p.Order != nil {
			ids = append(ids, p.Order.Items...)
		}
	}
	return orderKeys(ids)
}

// VisibleOrders is each project's order with the items that are open now, by the
// rule of the order itself (orderMembers). An item on a page without facts is
// hidden. Nothing leaves the store.
func VisibleOrders(c *spacestore.Catalog, projects []spacestore.ListedProject, facts map[string]OrderFacts) map[string]spacestore.ProjectOrder {
	keys := OrderedKeys(projects)
	members := orderMembers{}
	in := map[string][]string{}
	for _, row := range c.Pages {
		known, ok := facts[row.ID]
		if ok && !row.Archived && len(keys[row.ID]) > 0 {
			members.add(row, row.Title, known, keys[row.ID])
			in[row.ID] = row.Projects
		}
	}
	orders := map[string]spacestore.ProjectOrder{}
	for _, p := range projects {
		if p.Order == nil {
			continue
		}
		shown := members.visible(*p.Order)
		shown.Items = slices.DeleteFunc(shown.Items, func(id string) bool {
			page, _, _ := strings.Cut(id, ":")
			return !slices.Contains(in[page], p.Name)
		})
		orders[p.Name] = shown
	}
	return orders
}

// listedOrders reads no page: it takes what the list has read or kept.
func (s *Server) listedOrders(ctx context.Context, c *spacestore.Catalog, projects []spacestore.ListedProject, owners map[string]pageDisplay) (map[string]spacestore.ProjectOrder, error) {
	keys := OrderedKeys(projects)
	var ranked []*spacestore.CatalogPage
	for i := range c.Pages {
		if _, read := owners[c.Pages[i].ID]; read && len(keys[c.Pages[i].ID]) > 0 {
			ranked = append(ranked, &c.Pages[i])
		}
	}
	statuses, err := s.owner.Store.WorkStatuses(ctx, ranked)
	if err != nil {
		return nil, err
	}
	facts := map[string]OrderFacts{}
	for _, row := range ranked {
		known := owners[row.ID].order
		if state := statusState(statuses[row.ID]); state != "" {
			known.Completed = state == "done"
		}
		facts[row.ID] = known
	}
	return VisibleOrders(c, projects, facts), nil
}
