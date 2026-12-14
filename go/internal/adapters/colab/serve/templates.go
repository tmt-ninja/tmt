package serve

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
	"github.com/tmt-ninja/tmt/go/internal/extstate"
)

type TemplateRow struct {
	Name    string `json:"name"`
	ID      string `json:"id,omitempty"`
	Layout  string `json:"layout"`
	Summary string `json:"summary"`
	Source  string `json:"source"`
	Default bool   `json:"default"`
	UsedBy  int    `json:"usedBy"`
	Author  string `json:"author,omitempty"`
}
type TemplateListing struct {
	Default   string        `json:"default"`
	Gone      string        `json:"defaultGone,omitempty"`
	Templates []TemplateRow `json:"templates"`
}

func defaultTemplate(root string) string {
	layout, err := extstate.ExistingLayout(root, "colab", []string{"settings.json"})
	if err != nil || layout == nil {
		return ""
	}
	doc, err := extstate.New(root, filepath.Join(layout.Directory, "settings.json"), 4096, "tmt colab template ls")
	if err != nil {
		return ""
	}
	raw, err := doc.Read()
	var settings struct {
		Default string `json:"defaultTemplate"`
	}
	if err != nil || json.Unmarshal(raw, &settings) != nil || !colabschema.TemplateSelector(settings.Default) {
		return ""
	}
	return settings.Default
}

// ListTemplates opens an independent read-only fold so a long catalog scan
// never holds the service writer lock. Only display metadata leaves the fold.
func ListTemplates(ctx context.Context, root, exe string) (TemplateListing, error) {
	var out TemplateListing
	for _, b := range colabschema.BuiltInTemplates() {
		out.Templates = append(out.Templates, TemplateRow{Name: b.Name, Layout: b.Layout, Summary: b.Summary, Source: "builtIn"})
	}
	builtin := len(out.Templates)
	used := map[string]int{}
	var pages []string
	err := ReadLocal(ctx, root, exe, func(o *page.Owner) error {
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		for _, p := range catalog.Pages {
			pages = append(pages, p.ID)
			v, err := o.Read(ctx, p.ID)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				continue
			}
			meta, _ := v.Content["meta"].(object)
			if meta["pageType"] == "shell" {
				continue
			}
			if from, ok := meta["fromTemplate"].(object); ok {
				if name, ok := from["name"].(string); ok {
					used[name]++
				}
			}
			mark, ok := meta["template"].(object)
			if !ok {
				continue
			}
			name, _ := mark["name"].(string)
			summary, _ := mark["description"].(string)
			layout, _ := meta["layout"].(string)
			author, _ := meta["originalAuthor"].(string)
			out.Templates = append(out.Templates, TemplateRow{Name: name, ID: p.ID, Source: "space", Layout: cmp.Or(layout, "freeform"), Summary: summary, Author: author})
		}
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return TemplateListing{}, err
	}
	slices.SortFunc(out.Templates[builtin:], func(a, b TemplateRow) int { return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID)) })
	for i, row := range out.Templates {
		out.Templates[i].UsedBy = used[row.Name]
	}
	err = out.selectDefault(defaultTemplate(root), pages)
	return out, err
}

func (l *TemplateListing) selectDefault(selector string, pages []string) error {
	selected := -1
	for i, row := range l.Templates {
		if row.Name == selector {
			if selected >= 0 {
				return errors.New("COLAB_TEMPLATE_AMBIGUOUS")
			}
			selected = i
		}
	}
	if selected < 0 && len(selector) >= 8 {
		var match string
		for _, id := range pages {
			if strings.HasPrefix(id, selector) {
				if match != "" {
					return errors.New("COLAB_TEMPLATE_AMBIGUOUS")
				}
				match = id
			}
		}
		if match != "" {
			selected = slices.IndexFunc(l.Templates, func(r TemplateRow) bool { return r.ID == match })
		}
	}
	if selected < 0 {
		selected = 0
		l.Gone = selector
	}
	l.Templates[selected].Default = true
	l.Default = l.Templates[selected].Name
	return nil
}
