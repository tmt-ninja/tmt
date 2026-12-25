package colabcmd

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
)

func (c *command) resource(ctx context.Context, args []string) error {
	if len(args) < 2 {
		return errInputInvalid
	}
	verb := args[0]
	if verb == "list" {
		verb = "ls"
	}
	if verb == "rename" && len(args) >= 4 {
		args = slices.Insert(slices.Clone(args), 3, "--title")
	}
	var body object
	var expected string
	switch verb {
	case "ls":
		if len(args) != 2 {
			return errInputInvalid
		}
	case "update", "rename", "pin", "unpin", "remove", "restore":
		if len(args) < 3 || len(args)%2 != 1 {
			return errInputInvalid
		}
		body = object{"op": verb, "key": args[2]}
		if verb == "update" {
			body["op"] = "agentUpdate"
		}
		for i := 3; i < len(args); i += 2 {
			field, value := args[i], args[i+1]
			if value == "" {
				return errInputInvalid
			}
			switch {
			case field == "--expected-revision" && expected == "":
				expected = value
			case field == "--title" && (verb == "update" || verb == "rename") && body["title"] == nil, field == "--status" && verb == "update" && body["status"] == nil:
				body[strings.TrimPrefix(field, "--")] = value
			default:
				return errInputInvalid
			}
		}
		if (verb == "rename" || verb == "update") && len(body) == 2 {
			return errInputInvalid
		}
	default:
		return errInputInvalid
	}
	var id, base string
	var err error
	if verb == "ls" || verb == "update" {
		if err = c.withServe(func() (err error) {
			base, err = serve.ResourceBase(c.core, c.stop.Load)
			return err
		}); err == serve.ErrNotServing {
			return says(err, "Colab runs without Remote, and the links of the resources need its address. Look at tmt remote status, then run the command again.")
		} else if err != nil {
			return err
		}
	}
	err = serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
		var err error
		id, err = resolvePage(ctx, o, args[1])
		if err != nil || verb != "ls" {
			return err
		}
		v, err := o.Read(ctx, id)
		if err != nil {
			return err
		}
		rows := v.Resources(base)
		if c.json {
			return c.print(object{"pageId": id, "revision": v.Revision, "resources": rows})
		}
		if _, err = fmt.Fprintln(c.out, "revision", v.Revision); err != nil {
			return err
		}
		for _, r := range rows {
			if _, err = fmt.Fprintln(c.out, r.Key, r.Group, "·", r.Title); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil || verb == "ls" {
		return err
	}
	receipt := object{"key": body["key"]}
	if verb != "update" {
		return c.structured(ctx, id, expected, "resources", "page.resource", body, receipt)
	}
	operation, out, err := republish(ctx, func(operation string) (*colabstore.Outcome, error) {
		return serve.Publish(ctx, c.root, c.exe, id, func(o *page.Owner, v *page.View, w page.Writer) (*page.Publication, error) {
			if expected != "" && expected != v.Revision {
				return nil, colabstore.ErrConflict
			}
			if !slices.ContainsFunc(v.Resources(base), func(row page.Resource) bool { return row.Key == body["key"] }) {
				return nil, fmt.Errorf("%w: Resource key is not in the current index. Run tmt colab resource ls again.", errInputInvalid)
			}
			edit := object{"kind": "resources", "action": "page.resource", "body": body}
			if err := serve.AttributeResource(edit, w.ID, c.core, c.stop.Load); err != nil {
				return nil, err
			}
			return o.PrepareContent(ctx, v, w, operation, colabdecoder.ContentEdit{Structured: edit})
		})
	})
	if err != nil {
		return err
	}
	return c.structuredReceipt(id, operation, out, nil, receipt)
}
