package colabcmd

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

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
