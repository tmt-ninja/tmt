package colabcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

func manualState(meta object) any {
	if meta["pageType"] == "shell" {
		return nil
	}
	if state, ok := meta["pageState"].(string); ok {
		return state
	}
	return "todo"
}

// inspection is a page, its direct sub-pages and their catalog rows, all of one
// state of the space.
type inspection struct {
	catalog  *colabstore.Catalog
	rows     map[string]colabstore.CatalogPage
	reads    map[string]colabstore.PageRead
	id       string
	view     *page.View
	children []any
}

// Which sub-pages to read is known only from the page's content. The first pass
// reads the page, the second adds those sub-pages. If the links changed between
// the two, the third reads every page, so the reading ends whatever is written.
func (c *command) readInspection(ctx context.Context, o *page.Owner, selector string, list bool) (*inspection, error) {
	var want []string
	for pass := 0; ; pass++ {
		in := &inspection{rows: map[string]colabstore.CatalogPage{}, children: []any{}}
		var err error
		in.catalog, in.reads, err = o.Store.CatalogSnapshots(ctx, o.Key, func(catalog *colabstore.Catalog) ([]string, error) {
			var err error
			in.id, err = resolvePage(catalog, selector)
			if pass == 2 {
				return pageIDs(catalog.Pages), err
			}
			return append(want, in.id), err
		})
		if err != nil {
			return nil, err
		}
		for _, row := range in.catalog.Pages {
			in.rows[row.ID] = row
		}
		target, listed := in.reads[in.id]
		if !listed {
			return nil, errors.New("COLAB_PAGE_NOT_FOUND")
		}
		if target.Err != nil {
			return nil, target.Err
		}
		if in.view, err = o.Fold(ctx, target.Snapshot); err != nil {
			return nil, err
		}
		meta, _ := in.view.Content["meta"].(object)
		if list && manualState(meta) == nil {
			return nil, colabstore.ErrInvalid
		}
		// Only a frozen page differs here: the catalog lists it without a revision.
		if in.rows[in.id].Revision != in.view.Revision {
			return nil, colabstore.ErrConflict
		}
		if work, _ := meta["work"].(object); work != nil {
			if in.children, err = colabschema.WorkChildren(work); err != nil {
				return nil, err
			}
		}
		want = want[:0]
		missing := false
		for _, key := range in.children {
			child := key.(string)
			want = append(want, child)
			_, listed := in.rows[child]
			_, read := in.reads[child]
			missing = missing || listed && !read
		}
		if !missing {
			return in, nil
		}
	}
}

func pageIDs(rows []colabstore.CatalogPage) []string {
	ids := make([]string, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	return ids
}

// Read only direct children. Archived links stay in order but do not
// contribute to progress. An unavailable state cannot count as done.
func (c *command) inspectPage(ctx context.Context, o *page.Owner, selector string, list bool) error {
	in, err := c.readInspection(ctx, o, selector, list)
	if err != nil {
		return err
	}
	catalog, rows, id, v, children := in.catalog, in.rows, in.id, in.view, in.children
	meta, _ := v.Content["meta"].(object)
	state := manualState(meta)
	work, _ := meta["work"].(object)
	epoch, head := v.ReadHead()
	subpages := []object{}
	counts := map[string]int{"total": 0, "done": 0, "todo": 0, "inProgress": 0, "unknown": 0}
	for _, key := range children {
		child := key.(string)
		row, known := rows[child]
		item := object{"pageId": child, "archived": row.Archived, "state": nil, "title": nil}
		if number := catalog.Number(child); number != "" {
			item["workNumber"] = number
		}
		if known {
			var cv *page.View
			err := in.reads[child].Err
			if err == nil {
				cv, err = o.Fold(ctx, in.reads[child].Snapshot)
			}
			if err == nil {
				if cv.Revision != row.Revision {
					return colabstore.ErrConflict
				}
				cm, _ := cv.Content["meta"].(object)
				item["state"] = manualState(cm)
				if !row.Archived {
					item["title"] = cm["title"]
				}
			} else if ctx.Err() != nil {
				return ctx.Err()
			}
		}
		subpages = append(subpages, item)
		if row.Archived {
			continue
		}
		counts["total"]++
		switch item["state"] {
		case "done":
			counts["done"]++
		case "in-progress":
			counts["inProgress"]++
		case "todo":
			counts["todo"]++
		default:
			counts["unknown"]++
		}
	}
	var out object
	if list {
		stage := "in-progress"
		if counts["total"] == 0 {
			stage = "discussion"
		} else if counts["total"] == counts["done"] {
			stage = "done"
		}
		out = object{"spaceId": catalog.Space, "pageId": id, "title": meta["title"], "epoch": epoch, "membershipHead": head, "revision": v.Revision, "children": children, "subpages": subpages, "progress": counts, "stage": stage}
		if summary := work["summary"]; summary != nil {
			out["summary"] = summary
		}
		if !c.json {
			if _, err := fmt.Fprintf(c.out, "%s  %s (%d/%d done)\n", meta["title"], stage, counts["done"], counts["total"]); err != nil {
				return err
			}
			for _, item := range subpages {
				number, _ := item["workNumber"].(string)
				if _, err := fmt.Fprintln(c.out, numbered(item["pageId"].(string), number), item["title"], item["state"]); err != nil {
					return err
				}
			}
			return nil
		}
	} else {
		row := rows[id]
		if err := o.Store.LoadWorkStatus(ctx, &row); err != nil {
			return err
		}
		raw, err := json.Marshal(row)
		if err != nil {
			return err
		}
		var detail object
		if err = json.Unmarshal(raw, &detail); err != nil {
			return err
		}
		detail["title"], detail["state"], detail["progress"] = meta["title"], state, counts
		if progress := serve.SectionProgress(v); progress != nil && !row.Archived {
			detail["sectionProgress"] = progress
		}
		if rows[id].Archived {
			detail["title"] = nil
		}
		if state == nil {
			detail["progress"] = nil
		}
		for _, key := range []string{"owner", "priority", "next", "blocked", "team", "agent", "icon"} {
			if value, ok := meta[key]; ok {
				detail[key] = value
			}
		}
		out = v.ManagementDetail()
		out["page"] = detail
		if !c.json {
			_, err = fmt.Fprintln(c.out, numbered(id, row.WorkNumber), detail["title"], state)
			return err
		}
	}
	path := "/colab/p/" + catalog.ShortID(id)
	out["path"], out["link"], out["shortLink"], out["paired"], out["next"] = path, nil, nil, nil, []string{}
	door := serve.CreationDoor(c.core, c.stop.Load)
	if door.Origin != "" {
		out["link"], out["shortLink"] = door.Origin+path, door.Origin+path
		if door.Devices != nil {
			out["paired"] = *door.Devices > 0
		}
		if door.Devices == nil || *door.Devices == 0 {
			out["next"] = []string{"tmt remote pair"}
		}
	}
	return c.print(out)
}

// numbered is a page's human handle: its work number beside its ID, so
// people and agents can cite either.
func numbered(id, number string) string {
	if number == "" {
		return id
	}
	return number + " " + id
}

// work changes a page's sub-pages or summary. Create makes the page first, so a
// refused attach leaves it and says how to finish.
func (c *command) work(ctx context.Context, group, verb, selector string, args []string) error {
	flags := map[string]string{}
	var positional []string
	for len(args) > 0 {
		name := args[0]
		args = args[1:]
		if name == "--html" {
			flags[name] = "true"
			continue
		}
		if !strings.HasPrefix(name, "--") {
			positional = append(positional, name)
			continue
		}
		name, value, joined := strings.Cut(name, "=")
		if _, duplicate := flags[name]; duplicate || (!joined && len(args) == 0) {
			return colabstore.ErrInvalid
		}
		if !joined {
			value, args = args[0], args[1:]
		}
		flags[name] = value
	}
	allowed := map[string][]string{
		"subpage attach": {"--before", "--expected-revision"}, "subpage move": {"--before", "--expected-revision"},
		"subpage detach": {"--expected-revision"}, "subpage create": {"--title", "--html"},
		"summary set": {"--line1", "--line2", "--expected-revision"}, "summary clear": {"--expected-revision"},
	}[group+" "+verb]
	children := 1
	if group == "summary" || verb == "create" {
		children = 0
	}
	if allowed == nil || len(positional) != children {
		return colabstore.ErrInvalid
	}
	for name := range flags {
		if !slices.Contains(allowed, name) {
			return colabstore.ErrInvalid
		}
	}
	if group == "summary" && verb == "set" {
		for i, limit := range []int{24, 60} {
			name := fmt.Sprintf("--line%d", i+1)
			value, ok := flags[name]
			if !ok {
				return fmt.Errorf("%w: summary set requires both --line1 and --line2", errInputInvalid)
			}
			if utf8.RuneCountInString(value) > limit {
				return fmt.Errorf("%w: %s allows at most %d characters.", errInputInvalid, name, limit)
			}
		}
	}
	var id string
	resolved := map[string]string{}
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		if id, err = resolvePage(catalog, selector); err != nil {
			return err
		}
		for _, name := range []string{"child", "--before"} {
			named := flags[name]
			if name == "child" && len(positional) == 1 {
				named = positional[0]
			}
			if named == "" {
				continue
			}
			full, err := resolvePage(catalog, named)
			if err != nil {
				return fmt.Errorf("%w: %s is not a page of this space, or cannot be read now", serve.ErrLinkRefused, named)
			}
			resolved[name] = full
		}
		return nil
	})
	if err != nil {
		return err
	}
	body := object{}
	action := group + "." + verb
	switch action {
	case "summary.set":
		body["line1"], body["line2"] = flags["--line1"], flags["--line2"]
	case "summary.clear":
	case "subpage.create":
		return c.createSubpage(ctx, id, flags["--title"], flags["--html"] != "")
	default:
		body["pageId"] = resolved["child"]
		if before, ok := resolved["--before"]; ok {
			body["before"] = before
		}
	}
	return c.structured(ctx, id, flags["--expected-revision"], "work", action, body, object{})
}

func (c *command) createSubpage(ctx context.Context, parent, title string, html bool) error {
	title = strings.TrimSpace(title)
	if title == "" || strings.ContainsAny(title, "\r\n") || !utf8.ValidString(title) || len(title) > 256<<10 {
		return colabstore.ErrInvalid
	}
	// Refuse what the attach would refuse before a page exists.
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		ok, err := serve.CanAttach(ctx, o, parent, newID(), true)
		if err == nil && !ok {
			err = serve.ErrLinkRefused
		}
		return err
	})
	if err != nil {
		return err
	}
	req := serve.Create{Page: newID(), Title: title, PageType: "blocks"}
	if html {
		req.PageType, req.Layout = "", object{"kind": "column"}
		req.Source = "<h1>" + htmlEscaper.Replace(title) + "</h1>\n"
	}
	door := serve.CreationDoor(c.core, c.stop.Load)
	req.ObserveCaller(c.core, door, c.stop.Load)
	created, err := c.commitCreation(ctx, req, door)
	if err != nil {
		return err
	}
	var receipt bytes.Buffer
	out := c.out
	c.out = &receipt
	err = c.structured(ctx, parent, "", "work", "subpage.attach", object{"pageId": req.Page}, object{})
	c.out = out
	if err != nil {
		return fmt.Errorf("%w The page %s was created; finish with: tmt colab subpage attach %s %s", err, req.Page, parent, req.Page)
	}
	result := object{}
	if err := json.Unmarshal(receipt.Bytes(), &result); err != nil {
		return err
	}
	result["childPage"], result["title"] = req.Page, title
	for _, key := range []string{"path", "link", "shortLink", "paired", "next"} {
		result[key] = created[key]
	}
	return c.print(result)
}

var htmlEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

// Only the explicit confirmed form can discard content history.
func (c *command) reclaim(ctx context.Context, selector string, args []string) error {
	if len(args) == 0 {
		return c.cleanPage(ctx, selector)
	}
	if slices.Contains(args, "--dry-run") {
		return c.previewPage(ctx, selector, args)
	}
	discard, yes := slices.Contains(args, "--discard-content-history"), slices.Contains(args, "--yes")
	if len(args) != 2 || !discard || !yes {
		if discard && !yes && len(args) == 1 {
			return errors.New("COLAB_CONFIRMATION_REQUIRED")
		}
		return errors.New("invalid Colab command")
	}
	var id string
	if err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err == nil {
			id, err = resolvePage(catalog, selector)
		}
		return err
	}); err != nil {
		return err
	}
	report, err := serve.Reclaim(ctx, c.root, c.exe, id)
	if err != nil {
		return err
	}
	if !c.json {
		_, err = fmt.Fprintf(c.out, "Discarded the content history of %s; freed %d compressed bytes.\n", id, report.Freed)
		return err
	}
	return c.print(report)
}

type orderConflict struct{ current colabstore.ProjectOrder }

func (e *orderConflict) Error() string {
	return "The project order changed. Read the current order before moving the item."
}

func (c *command) order(ctx context.Context, args []string) error {
	if len(args) < 3 || args[0] != "order" {
		return errInputInvalid
	}
	req := serve.OrderRequest{Project: args[2]}
	switch args[1] {
	case "show":
		if len(args) != 3 {
			return errInputInvalid
		}
	case "move":
		if len(args) < 5 || args[3] == "" {
			return errInputInvalid
		}
		req.Item = args[3]
		req.Revision = -1
		for args = args[4:]; len(args) > 0; {
			key, val, joined := strings.Cut(args[0], "=")
			args = args[1:]
			if !joined && (key == "--revision" || key == "--before") {
				if len(args) == 0 {
					return errInputInvalid
				}
				val, args = args[0], args[1:]
			}
			switch {
			case key == "--revision" && req.Revision < 0:
				rev, err := strconv.ParseInt(val, 10, 64)
				if err != nil || rev < 0 {
					return errInputInvalid
				}
				req.Revision = rev
			case key == "--before" && val != "" && req.Position == "":
				req.Position, req.Before = "before", val
			case (key == "--last" || key == "--unrank") && !joined && req.Position == "":
				req.Position = key[2:]
			default:
				return errInputInvalid
			}
		}
		if req.Position == "" || req.Revision < 0 {
			return errInputInvalid
		}
	default:
		return errInputInvalid
	}
	reply, err := serve.WorkOrder(ctx, c.root, c.exe, req)
	if err != nil {
		return err
	}
	if reply.Conflict {
		return &orderConflict{reply.Current}
	}
	out := object{"revision": reply.Current.Revision, "items": reply.Current.Items}
	if req.Item == "" {
		if len(reply.Details) != len(reply.Current.Items) {
			return serve.ErrUnavailable
		}
		if reply.Details == nil {
			reply.Details = []object{}
		}
		out["itemDetails"] = reply.Details
	} else if reply.Current.Revision == req.Revision {
		out["changed"] = false
	}
	if c.json {
		return c.print(out)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "WORK ORDER\n  project   %s\n  revision  %d\n", req.Project, reply.Current.Revision)
	for i, id := range reply.Current.Items {
		label := id
		if req.Item == "" {
			detail := reply.Details[i]
			label = fmt.Sprintf("%s %s", detail["number"], detail["title"])
		}
		fmt.Fprintf(&b, "  item      %d. %s\n", i+1, label)
	}
	if out["changed"] == false {
		b.WriteString("  result    Order unchanged.\n")
	}
	_, err = fmt.Fprint(c.out, b.String())
	return err
}
