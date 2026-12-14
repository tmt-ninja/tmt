package colabcmd

import (
	"cmp"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"maps"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/page"
	"github.com/tmt-ninja/tmt/go/internal/adapters/colab/serve"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

func decodeInput(s string) (any, error) {
	if !jsontext.Value(s).IsValid() {
		return nil, colabstore.ErrInvalid
	}
	d := json.NewDecoder(strings.NewReader(s))
	d.UseNumber()
	var v any
	err := d.Decode(&v)
	return v, err
}

func (c *command) blockOps(verb string, args []string) ([]any, error) {
	if verb == "batch" {
		if len(args) != 2 || args[0] != "--file" {
			return nil, colabstore.ErrInvalid
		}
		raw, err := readSource(c.stdin, args[1])
		if err != nil {
			return nil, err
		}
		v, err := decodeInput(raw)
		if err != nil {
			return nil, err
		}
		if wrapper, ok := v.(object); ok && len(wrapper) == 1 {
			v = wrapper["ops"]
		}
		ops, ok := v.([]any)
		if !ok || len(ops) == 0 || len(ops) > 256 {
			return nil, colabstore.ErrInvalid
		}
		return ops, nil
	}
	op := object{"op": verb}
	switch verb {
	case "insert":
	case "move", "delete", "restore", "text", "retype", "reask", "props":
		if len(args) == 0 || !colabmodel.ValidGeneratedID(args[0]) {
			return nil, colabstore.ErrInvalid
		}
		op["id"] = args[0]
		args = args[1:]
	default:
		return nil, colabstore.ErrInvalid
	}
	for len(args) > 0 {
		if len(args) < 2 {
			return nil, colabstore.ErrInvalid
		}
		key, ok := strings.CutPrefix(args[0], "--")
		if _, dup := op[key]; !ok || dup {
			return nil, colabstore.ErrInvalid
		}
		value := args[1]
		args = args[2:]
		switch key {
		case "type", "text", "parent", "after", "cell", "find", "replace":
			op[key] = value
		case "props", "set", "unset":
			v, err := decodeInput(value)
			if err != nil {
				return nil, err
			}
			op[key] = v
		case "file", "base-file":
			if verb != "text" {
				return nil, colabstore.ErrInvalid
			}
			k := map[string]string{"file": "set", "base-file": "base"}[key]
			if _, ok := op[k]; ok {
				return nil, colabstore.ErrInvalid
			}
			v, err := readSource(c.stdin, value)
			if err != nil {
				return nil, err
			}
			op[k] = v
		default:
			return nil, colabstore.ErrInvalid
		}
	}
	if verb == "text" && op["find"] != nil {
		if op["replace"] == nil {
			return nil, colabstore.ErrInvalid
		}
		op["replace"] = object{"find": op["find"], "with": op["replace"]}
		delete(op, "find")
	}
	return []any{op}, nil
}

// The verified projection is a tree. Resolve equal sibling positions by ID
// so a batch and its replay always list the same order.
func blockTree(blocks object, all bool) []object {
	children := map[string][]object{}
	for id, value := range blocks {
		b := value.(object)
		if b["deleted"] != nil && !all {
			continue
		}
		row := maps.Clone(b)
		row["id"] = id
		parent := row["parent"].(string)
		children[parent] = append(children[parent], row)
	}
	rows := []object{}
	var visit func(string, int)
	visit = func(parent string, depth int) {
		siblings := children[parent]
		slices.SortFunc(siblings, func(a, b object) int {
			return cmp.Or(cmp.Compare(a["pos"].(string), b["pos"].(string)), cmp.Compare(a["id"].(string), b["id"].(string)))
		})
		for _, row := range siblings {
			row["depth"] = depth
			rows = append(rows, row)
			visit(row["id"].(string), depth+1)
		}
	}
	visit("root", 0)
	return rows
}

func (c *command) block(ctx context.Context, args []string) error {
	if len(args) < 2 || !colabmodel.ValidGeneratedID(args[1]) {
		return colabstore.ErrInvalid
	}
	verb, id := args[0], args[1]
	if verb == "get" && len(args) == 3 || verb == "ls" && (len(args) == 2 || len(args) == 3 && args[2] == "--all") {
		return serve.ReadLocal(ctx, c.root, c.exe, func(o *page.Owner) error {
			v, err := o.Read(ctx, id)
			if err != nil {
				return err
			}
			blocks, ok := v.Content["blocks"].(object)
			if !ok {
				return colabstore.ErrInvalid
			}
			if verb == "ls" {
				meta, _ := v.Content["meta"].(object)
				return c.print(object{"pageId": id, "title": meta["title"], "revision": v.Revision, "blocks": blockTree(blocks, len(args) == 3)})
			}
			b, ok := blocks[args[2]].(object)
			if !ok {
				return colabstore.ErrInvalid
			}
			shown := maps.Clone(b)
			text, _ := shown["text"].(object)
			base, _ := text["s"].(string)
			shown["id"], shown["base"], shown["depth"] = args[2], base, 0
			return c.print(object{"pageId": id, "revision": v.Revision, "block": shown})
		})
	}
	ops, err := c.blockOps(verb, args[2:])
	if err != nil {
		return err
	}
	ids := []string{}
	for _, raw := range ops {
		op, ok := raw.(object)
		if !ok {
			return colabstore.ErrInvalid
		}
		if op["op"] == "insert" || op["op"] == "table.add-row" {
			if _, exists := op["id"]; !exists {
				op["id"] = newID()
			}
			key, _ := op["id"].(string)
			if !colabmodel.ValidGeneratedID(key) {
				return colabstore.ErrInvalid
			}
			ids = append(ids, key)
		}
	}
	return c.structured(ctx, id, "", "blocks", "block.batch", object{"ops": ops}, object{"blockIds": ids})
}
