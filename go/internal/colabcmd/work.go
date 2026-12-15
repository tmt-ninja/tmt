package colabcmd

import (
	"context"
	"encoding/json"
	"fmt"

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

// Read only direct children. Archived links stay in order but do not
// contribute to progress. An unavailable state cannot count as done.
func (c *command) inspectPage(ctx context.Context, o *page.Owner, catalog *colabstore.Catalog, id string, v *page.View, list bool) error {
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
	if head.Revision != catalog.Revision || rows[id].Revision != v.Revision {
		return colabstore.ErrConflict
	}
	work, _ := meta["work"].(object)
	children := []any{}
	if work != nil {
		var err error
		children, err = colabschema.WorkChildren(work)
		if err != nil {
			return err
		}
	}
	subpages := []object{}
	counts := map[string]int{"total": 0, "done": 0, "todo": 0, "inProgress": 0, "unknown": 0}
	for _, key := range children {
		child := key.(string)
		row, known := rows[child]
		item := object{"pageId": child, "archived": row.Archived, "state": nil, "title": nil}
		if known {
			cv, err := o.Read(ctx, child)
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
	token, err := o.Store.ListToken(ctx)
	if err != nil {
		return err
	}
	if token != catalog.Token {
		return colabstore.ErrConflict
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
				if _, err := fmt.Fprintln(c.out, item["pageId"], item["title"], item["state"]); err != nil {
					return err
				}
			}
			return nil
		}
	} else {
		raw, err := json.Marshal(rows[id])
		if err != nil {
			return err
		}
		var detail object
		if err = json.Unmarshal(raw, &detail); err != nil {
			return err
		}
		detail["title"], detail["state"], detail["progress"] = meta["title"], state, counts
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
			_, err = fmt.Fprintln(c.out, id, detail["title"], state)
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
