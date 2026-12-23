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

// A page with the direct sub-pages its content names, as one moment of the
// space has them.
type family struct {
	catalog  *colabstore.Catalog
	id       string
	page     *page.View
	children []any
	views    map[string]*page.View // the listed sub-pages that could be read
}

// readFamily never compares what it read in two moments. Only the page's
// content names its sub-pages, so a first moment reads the page alone and the
// next takes them with it, and one more follows when the page has named another
// meanwhile. The set only grows and the space holds a bounded number of pages,
// so this ends, and what others write never fails it.
func readFamily(ctx context.Context, o *page.Owner, selector string) (family, error) {
	wanted := map[string]bool{}
	for {
		var f family
		var parent *colabstore.PageSnapshot
		children := map[string]*colabstore.PageSnapshot{}
		rows := map[string]bool{}
		err := o.Store.ReadTogether(ctx, o.Key, func(m *colabstore.Reading) (err error) {
			if f.catalog, err = m.Catalog(); err != nil {
				return err
			}
			if f.id, err = resolvePage(f.catalog, selector); err != nil {
				return err
			}
			if parent, err = m.Page(f.id); err != nil {
				return err
			}
			for _, row := range f.catalog.Pages {
				rows[row.ID] = true
				if wanted[row.ID] {
					// A sub-page that cannot be read counts as unknown.
					if p, err := m.Page(row.ID); err == nil {
						children[row.ID] = p
					}
				}
			}
			return ctx.Err()
		})
		if err != nil {
			return f, err
		}
		if f.page, err = foldListed(ctx, o, parent); err != nil {
			return f, err
		}
		meta, _ := f.page.Content["meta"].(object)
		if work, _ := meta["work"].(object); work != nil {
			if f.children, err = colabschema.WorkChildren(work); err != nil {
				return f, err
			}
		}
		complete := true
		for _, key := range f.children {
			if child := key.(string); rows[child] && !wanted[child] {
				wanted[child], complete = true, false
			}
		}
		if !complete {
			continue
		}
		f.views = map[string]*page.View{}
		for child, p := range children {
			v, err := foldListed(ctx, o, p)
			switch {
			case err == nil:
				f.views[child] = v
			case errors.Is(err, colabstore.ErrConflict):
				return f, err
			case ctx.Err() != nil:
				return f, ctx.Err()
			}
		}
		return f, nil
	}
}

// foldListed folds a page for a listing. A page with a forked writer stream
// has no listed revision, so a listing refuses it: that conflict is in the
// store and stays, unlike a write under way.
func foldListed(ctx context.Context, o *page.Owner, p *colabstore.PageSnapshot) (*page.View, error) {
	v, err := o.Fold(ctx, p)
	if err == nil && p.Frozen {
		return nil, colabstore.ErrConflict
	}
	return v, err
}

// Read only direct children. Archived links stay in order but do not
// contribute to progress. An unavailable state cannot count as done.
func (c *command) inspectPage(ctx context.Context, o *page.Owner, selector string, list bool) error {
	f, err := readFamily(ctx, o, selector)
	if err != nil {
		return err
	}
	catalog, id, v, children := f.catalog, f.id, f.page, f.children
	meta, _ := v.Content["meta"].(object)
	state := manualState(meta)
	if list && state == nil {
		return colabstore.ErrInvalid
	}
	epoch, head := v.ReadHead()
	rows := map[string]colabstore.CatalogPage{}
	for _, row := range catalog.Pages {
		rows[row.ID] = row
	}
	work, _ := meta["work"].(object)
	if children == nil {
		children = []any{}
	}
	subpages := []object{}
	counts := map[string]int{"total": 0, "done": 0, "todo": 0, "inProgress": 0, "unknown": 0}
	for _, key := range children {
		child := key.(string)
		row, known := rows[child]
		item := object{"pageId": child, "archived": row.Archived, "state": nil, "title": nil}
		if number := catalog.Number(child); number != "" {
			item["workNumber"] = number
		}
		if cv := f.views[child]; known && cv != nil {
			cm, _ := cv.Content["meta"].(object)
			item["state"] = manualState(cm)
			if !row.Archived {
				item["title"] = cm["title"]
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
