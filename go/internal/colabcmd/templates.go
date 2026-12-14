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
	if len(args) < 1 || len(args) > 2 {
		return colabstore.ErrInvalid
	}
	if len(args) == 1 {
		if args[0] != "ls" && args[0] != "default" {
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
