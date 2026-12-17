package colabcmd

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"
	"unicode"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/pagecheck"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/clistyle"
)

//go:embed templates/*.html
var builtInTemplateFiles embed.FS

// Both the CLI and the owner read the same templates alongside the staged app and skills.
type commandAssets struct{ fs.FS }

func (a commandAssets) Open(name string) (fs.File, error) {
	if name == "templates" || strings.HasPrefix(name, "templates/") {
		return builtInTemplateFiles.Open(name)
	}
	return a.FS.Open(name)
}

func (c *command) template(ctx context.Context, args []string) error {
	if len(args) > 1 && args[0] == "save" {
		return c.saveTemplate(ctx, args[1], args[2:])
	}
	if len(args) < 1 || len(args) > 2 {
		return colabstore.ErrInvalid
	}
	if len(args) == 1 {
		if args[0] != "ls" && args[0] != "list" && args[0] != "default" {
			return colabstore.ErrInvalid
		}
		listing, err := serve.ListTemplates(ctx, c.root, c.exe)
		if err != nil {
			return err
		}
		if args[0] == "default" {
			return c.templateDefault(listing.Selected(), listing.Gone, false)
		}
		if c.json {
			return c.print(listing)
		}
		for _, row := range listing.Templates {
			if _, err := fmt.Fprintln(c.out, row.Name, row.Layout, row.Summary); err != nil {
				return err
			}
		}
		return nil
	}
	action, selector := args[0], args[1]
	if action == "show" {
		return c.showTemplate(ctx, selector)
	}
	if action == "default" && selector == "--reset" {
		selector = "starter"
	}
	if action != "default" && action != "remove" || selector == "" || strings.HasPrefix(selector, "-") {
		return colabstore.ErrInvalid
	}
	row, err := serve.FindTemplate(ctx, c.root, c.exe, selector)
	if err != nil {
		return err
	}
	if action == "default" {
		if _, err := serve.SetDefaultTemplate(ctx, c.root, row, false); err != nil {
			return err
		}
		return c.templateDefault(row, "", true)
	}
	if row.ID == "" {
		return errors.New("COLAB_TEMPLATE_BUILT_IN")
	}
	out, err := serve.Edit(ctx, c.root, c.exe, row.ID, newID(), func(v *page.View) (colabdecoder.ContentEdit, error) {
		mark, err := v.Template()
		if err != nil || mark.Name != row.Name {
			return colabdecoder.ContentEdit{}, errors.New("COLAB_TEMPLATE_UNKNOWN")
		}
		return colabdecoder.ContentEdit{Structured: object{"kind": "template", "action": "template.clear", "body": object{}}}, nil
	})
	if err != nil {
		return err
	}
	reset, err := serve.SetDefaultTemplate(ctx, c.root, row, true)
	if err != nil {
		return err
	}
	if !c.json {
		_, err = fmt.Fprintln(c.out, "Removed template", row.Name)
		return err
	}
	return c.print(object{"pageId": row.ID, "name": row.Name, "usedBy": row.UsedBy, "defaultReset": reset, "revision": out.Revision, "changed": out.Status == "committed"})
}

func (c *command) templateDefault(row serve.TemplateRow, gone string, changed bool) error {
	if !c.json {
		_, err := fmt.Fprintln(c.out, "Default template", row.Name)
		return err
	}
	result := object{"default": row.Name}
	if row.ID != "" {
		result["id"] = row.ID
	}
	if gone != "" {
		result["defaultGone"] = gone
	}
	if changed {
		result["changed"] = true
	}
	return c.print(result)
}

func (c *command) saveTemplate(ctx context.Context, selector string, args []string) error {
	options := map[string]string{}
	for len(args) > 0 {
		key, value, joined := strings.Cut(args[0], "=")
		args = args[1:]
		if _, duplicate := options[key]; duplicate || key != "--name" && key != "--description" {
			return errInputInvalid
		}
		if !joined {
			if len(args) == 0 {
				return errInputInvalid
			}
			value, args = args[0], args[1:]
		}
		options[key] = value
	}
	name, ok := options["--name"]
	if !ok {
		return errInputInvalid
	}
	var id, short string
	err := serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		catalog, err := o.Store.Catalog(ctx, o.Key)
		if err != nil {
			return err
		}
		id, err = resolvePage(catalog, selector)
		short = catalog.ShortID(id)
		return err
	})
	if err != nil {
		return err
	}
	var desc *string
	if value, ok := options["--description"]; ok {
		desc = &value
	}
	out, err := serve.SaveTemplate(ctx, c.root, c.exe, id, newID(), name, desc)
	if err != nil {
		return err
	}
	if !c.json {
		if out["changed"] == true {
			_, err = fmt.Fprintf(c.out, "Saved page %s as template %s\n", short, name)
		} else {
			_, err = fmt.Fprintf(c.out, "Page %s is already template %s\n", short, name)
		}
		if err != nil {
			return err
		}
		noun := "comments"
		if out["rules"] == 1 {
			noun = "comment"
		}
		_, err = fmt.Fprintf(c.out, "  rules     %d block %s\n  layout    %s\ntmt colab page create --html --reason \"<why HTML>\" --title \"Week 43\" --template %s\n", out["rules"], noun, out["layout"], name)
		return err
	}
	return c.print(out)
}

func (c *command) builtInSource(name string) (string, error) {
	return serve.BuiltInSource(c.app, name, "Your agent name", newID, "")
}

func (c *command) showTemplate(ctx context.Context, selector string) error {
	list, err := serve.ListTemplates(ctx, c.root, c.exe)
	if err != nil {
		return err
	}
	row, err := list.Lookup(selector)
	if err != nil {
		return err
	}
	var source, short string
	var updated *int64
	if row.ID == "" {
		source, err = c.builtInSource(row.Name)
	} else {
		err = serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
			catalog, e := o.Store.Catalog(ctx, o.Key)
			if e != nil {
				return e
			}
			short = catalog.ShortID(row.ID)
			for _, p := range catalog.Pages {
				if p.ID == row.ID {
					updated = p.Updated
					break
				}
			}
			v, e := o.Read(ctx, row.ID)
			if e != nil {
				return e
			}
			mark, e := v.Template()
			if e != nil || mark.Name != row.Name {
				return errors.New("COLAB_TEMPLATE_UNKNOWN")
			}
			source = mark.Source
			return nil
		})
	}
	if err != nil {
		return err
	}
	rules := serve.TemplateRules(source)
	if c.json {
		return c.print(struct {
			serve.TemplateRow
			Revision string   `json:"revision"`
			Rules    []string `json:"rules"`
			Updated  *int64   `json:"lastUpdateAtMs,omitempty"`
		}{row, page.TemplateRevision(source), rules, updated})
	}
	var b strings.Builder
	fmt.Fprintln(&b, clistyle.Escape(row.Name))
	origin := "built in (TMT)"
	if row.ID != "" {
		fmt.Fprintln(&b, "id", short)
		origin = "this space"
		if row.Author != "" {
			origin += " · by " + clistyle.Escape(row.Author)
		}
		if updated != nil {
			origin += " · " + lastEditText(*updated, time.Now().UnixMilli())
		}
	}
	noun := "pages"
	if row.UsedBy == 1 {
		noun = "page"
	}
	fmt.Fprintf(&b, "layout %s\nsource %s\nused by %d %s\n", row.Layout, origin, row.UsedBy, noun)
	if len(rules) == 0 {
		b.WriteString("rules none\n")
	}
	for i, text := range rules {
		if i == 0 {
			b.WriteString("rules ")
		}
		r := []rune(text)
		if len(r) > 110 {
			text = strings.TrimRightFunc(string(r[:109]), unicode.IsSpace) + "…"
		}
		fmt.Fprintf(&b, "%d %s\n", i+1, clistyle.Escape(text))
	}
	if row.ID != "" {
		fmt.Fprintf(&b, "tmt colab page read %s shows the full source\n", short)
	} else {
		fmt.Fprintf(&b, "tmt colab page create --html --reason \"<why HTML>\" --title \"…\" --template %s\n", row.Name)
	}
	_, err = fmt.Fprint(c.out, b.String())
	if err == nil && list.Gone != "" && c.stderr != nil {
		_, err = fmt.Fprintf(c.stderr, "The default template %s no longer exists. Page create uses starter. Run tmt colab template default --reset.\n", clistyle.Escape(list.Gone))
	}
	return err
}

func (c *command) startTemplate(ctx context.Context, req *serve.Create, selector string) error {
	row, gone, err := serve.StartTemplate(ctx, c.root, c.exe, selector)
	if err != nil {
		return err
	}
	if gone != "" && c.stderr != nil {
		fmt.Fprintln(c.stderr, "Default template unavailable, using starter.")
	}
	req.Template, req.TemplatePage = row.Name, row.ID
	req.Layout = object{"kind": row.Layout}
	if row.ID == "" {
		source, err := serve.BuiltInSource(c.app, row.Name, req.CreatorName(), newID, "")
		req.Source = source
		return err
	}
	return serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		v, err := o.Read(ctx, row.ID)
		if err != nil {
			return err
		}
		tpl, err := v.Template()
		if err != nil || tpl.Name != row.Name {
			return errors.New("COLAB_TEMPLATE_CHANGED")
		}
		meta, _ := v.Content["meta"].(object)
		if meta["layout"] == nil {
			return errors.New("COLAB_TEMPLATE_NEEDS_LAYOUT")
		}
		req.Layout["kind"] = meta["layout"]
		if reason := meta["layoutReason"]; reason != nil {
			req.Layout["reason"] = reason
		}
		req.Source, err = pagecheck.RewriteTemplateAgents(tpl.Source, req.CreatorName())
		return err
	})
}
