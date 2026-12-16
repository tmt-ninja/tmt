package colabcmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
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
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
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
	exists := slices.Contains(catalog.Projects, name)
	if args[0] != "create" && !exists {
		return colabstore.ErrProjectNotFound
	}
	change := serve.ProjectSetting{Space: catalog.Space, Name: name}
	out := object{"spaceId": catalog.Space, "name": name}
	rows := []clistyle.DetailField{{Label: "project", Value: name}}
	var label, value string
	switch {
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
	return c.projectOutput(out, append(rows, clistyle.DetailField{Label: label, Value: value}))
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
