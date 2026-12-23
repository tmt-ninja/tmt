package colabcmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

func (c *command) project(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errInputInvalid
	}
	list := args[0] == "ls" || args[0] == "list"
	if list && len(args) != 1 || !list && len(args) < 2 {
		return errInputInvalid
	}
	var catalog *colabstore.Catalog
	var settings map[string]colabstore.ProjectSettings
	err := serve.ReadAtOneMoment(ctx, c.root, c.exe, func(o *page.Owner) error {
		var err error
		catalog, err = o.Store.Catalog(ctx, o.Key)
		if err == nil && list {
			settings, err = o.Store.ProjectSettings(ctx)
		}
		return err
	})
	if err != nil {
		return err
	}
	if list {
		return c.listProjects(catalog, settings)
	}
	name := args[1]
	switch args[0] {
	case "add", "remove", "rm":
		return c.projectMembership(ctx, catalog, args[0] == "add", name, args[2:])
	case "pin", "unpin":
		return c.projectPins(ctx, catalog, args[0] == "pin", name, args[2:])
	}
	exists := slices.Contains(catalog.Projects, name)
	if args[0] != "create" && !exists {
		return colabstore.ErrProjectNotFound
	}
	change := serve.ProjectSetting{Space: catalog.Space, Name: name}
	out := object{"spaceId": catalog.Space, "name": name}
	rows := []clistyle.DetailField{{Label: "project", Value: name}}
	var label, value string
	switch {
	case args[0] == "rename" && len(args) == 3, args[0] == "delete" && len(args) == 2:
		change.Action = args[0]
		if change.Action == "rename" {
			change.Value = args[2]
			out["to"] = args[2]
			rows = append(rows, clistyle.DetailField{Label: "renamed to", Value: args[2]})
		}
		pages := 0
		for _, p := range catalog.Pages {
			if slices.Contains(p.Projects, name) {
				pages++
			}
		}
		out["pages"] = pages
		label, value = "pages", strconv.Itoa(pages)
	case args[0] == "create" && len(args) == 2:
		change.Action = "create"
		out["changed"] = !exists
		label, value = "status", "created"
		if exists {
			value = "unchanged"
			return c.projectOutput(out, append(rows, clistyle.DetailField{Label: label, Value: value}))
		}
	case args[0] == "set" && len(args) >= 3:
		key, v, joined := strings.Cut(args[2], "=")
		if !joined && len(args) == 4 {
			if strings.HasPrefix(args[3], "--") {
				return errInputInvalid
			}
			v = args[3]
		}
		field := ""
		switch {
		case !joined && len(args) == 3 && key == "--clear-repo":
			field, label, value = "repo", "repository", "none"
		case !joined && len(args) == 3 && key == "--clear-release-tag-prefix":
			field, label, value = "releaseTagPrefix", "release tag prefix", "any tag"
		case joined && len(args) == 3 || !joined && len(args) == 4:
			value = v
			switch key {
			case "--repo":
				field, label = "repo", "repository"
			case "--prefix":
				field, label = "prefix", "prefix"
			case "--release-tag-prefix":
				field, label = "releaseTagPrefix", "release tag prefix"
				if v == "" {
					key, value = "--clear-release-tag-prefix", "any tag"
				}
			default:
				return errInputInvalid
			}
		default:
			return errInputInvalid
		}
		change.Action, change.Value = strings.TrimPrefix(key, "--"), v
		if field == "repo" {
			rows = nil
		}
		out[field] = nil
		if v != "" {
			out[field] = v
		}
	default:
		return errInputInvalid
	}
	if err := c.submitProject(ctx, change); err != nil {
		return err
	}
	return c.projectOutput(out, append(rows, clistyle.DetailField{Label: label, Value: value}))
}
func (c *command) submitProject(ctx context.Context, change serve.ProjectSetting) error {
	if err := serve.SetProject(ctx, c.root, c.exe, change); err != nil {
		switch {
		case errors.Is(err, colabstore.ErrInvalid):
			return errInputInvalid
		case errors.Is(err, colabstore.ErrConflict):
			return errors.New("COLAB_CONFLICT")
		default:
			return err
		}
	}
	return nil
}

func (c *command) projectOutput(out object, rows []clistyle.DetailField) error {
	if c.json {
		return c.print(out)
	}
	var term clistyle.Terminal
	if f, ok := c.out.(*os.File); ok {
		term = clistyle.OutputTerminal(f, false, nil)
	}
	return clistyle.WriteDetail(c.out, term, "PROJECTS", rows)
}

func (c *command) listProjects(catalog *colabstore.Catalog, settings map[string]colabstore.ProjectSettings) error {
	counts := map[string]int{}
	for _, p := range catalog.Pages {
		for _, name := range p.Projects {
			counts[name]++
		}
	}
	type entry struct {
		Name   string `json:"name"`
		Pages  int    `json:"pages"`
		Pinned *int   `json:"pinned"`
		colabstore.ProjectSettings
	}
	projects := make([]entry, 0, len(catalog.Projects))
	var rows []clistyle.DetailField
	for _, name := range catalog.Projects {
		n := counts[name]
		e := entry{Name: name, Pages: n, ProjectSettings: settings[name]}
		text := fmt.Sprintf("%s · %d page", name, n)
		if n != 1 {
			text += "s"
		}
		if i := slices.Index(catalog.Pins.Names, name); i >= 0 {
			pos := i + 1
			e.Pinned = &pos
			text += fmt.Sprintf(" · pinned %d", pos)
		}
		projects = append(projects, e)
		rows = append(rows, clistyle.DetailField{Label: "project", Value: text})
	}
	if len(projects) == 0 {
		rows = append(rows, clistyle.DetailField{Label: "projects", Value: "none"})
	} else if catalog.Pins.Automatic {
		rows = append(rows, clistyle.DetailField{Label: "pinned", Value: "automatic: your most recently used projects, until you pin one"})
	}
	return c.projectOutput(object{"spaceId": catalog.Space, "pinsAutomatic": catalog.Pins.Automatic, "projects": projects}, rows)
}

func (c *command) projectMembership(ctx context.Context, cat *colabstore.Catalog, add bool, selector string, names []string) error {
	if len(names) == 0 {
		return errInputInvalid
	}
	id, err := resolvePage(cat, selector)
	if err != nil {
		return err
	}
	var before []string
	for _, p := range cat.Pages {
		if p.ID == id {
			before = p.Projects
			break
		}
	}
	next := make([]string, 0, len(before)+len(names))
	for _, name := range before {
		if add || !slices.Contains(names, name) {
			next = append(next, name)
		}
	}
	if add {
		for _, name := range names {
			if !colabstore.ValidProject(name) {
				return errInputInvalid
			}
		}
		next = append(next, names...)
		slices.Sort(next)
		next = slices.Compact(next)
	}
	changed := !slices.Equal(before, next)
	status := "unchanged"
	if changed {
		if err = c.submitProject(ctx, serve.ProjectSetting{Space: cat.Space, Page: id, Action: "membership", Names: next}); err != nil {
			return err
		}
		status = "removed"
		if add {
			status = "added"
		}
	}
	value := strings.Join(next, ", ")
	if len(next) == 0 {
		value = "none"
	}
	return c.projectOutput(object{"spaceId": cat.Space, "pageId": id, "projects": next, "changed": changed}, []clistyle.DetailField{{Label: "page", Value: id}, {Label: "projects", Value: value}, {Label: "status", Value: status}})
}

func (c *command) projectPins(ctx context.Context, cat *colabstore.Catalog, pin bool, name string, args []string) error {
	if !slices.Contains(cat.Projects, name) {
		return colabstore.ErrProjectNotFound
	}
	shown := cat.Pins.Names
	next := make([]string, 0, len(shown)+1)
	for _, held := range shown {
		if held != name {
			next = append(next, held)
		}
	}
	var position *int
	label := "no"
	if pin {
		place := len(next) + 1
		if len(args) > 0 {
			var raw string
			switch {
			case len(args) == 2 && args[0] == "--position":
				raw = args[1]
			case len(args) == 1 && strings.HasPrefix(args[0], "--position="):
				raw = strings.TrimPrefix(args[0], "--position=")
			default:
				return errInputInvalid
			}
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > place {
				return errInputInvalid
			}
			place = n
		}
		next = slices.Insert(next, place-1, name)
		position = &place
		label = fmt.Sprintf("place %d", place)
	} else if len(args) > 0 {
		return errInputInvalid
	}
	changed := !slices.Equal(next, shown) || pin && cat.Pins.Automatic
	status := "unchanged"
	if changed {
		if err := c.submitProject(ctx, serve.ProjectSetting{Space: cat.Space, Action: "pins", Names: next}); err != nil {
			return err
		}
		status = "unpinned"
		if pin {
			status = "pinned"
		}
	}
	return c.projectOutput(object{"spaceId": cat.Space, "name": name, "position": position, "pinned": pin, "changed": changed}, []clistyle.DetailField{{Label: "project", Value: name}, {Label: "pinned", Value: label}, {Label: "status", Value: status}})
}
