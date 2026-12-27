// Package pageops has the operations on a page's blocks that every way in uses:
// the block commands of tmt colab, and the tools of a shared page. It knows
// blocks and nothing of where they are kept or who asks: no database, no file and
// no HTTP.
package pageops

import (
	"cmp"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

type object = map[string]any

// ErrNoBlock reports a reference to a block that the page does not have.
var ErrNoBlock = errors.New("COLAB_BLOCK_NOT_FOUND")

const blockLink = "colab://block/"

// Types is the reference of the block types, each with an example.
func Types() []map[string]any {
	var types []object
	for _, spec := range colabschema.BlockCatalog() {
		example := object{}
		if spec.ExampleProps != "" {
			example["props"] = json.RawMessage(spec.ExampleProps)
		}
		if spec.ExampleText != "" {
			example["text"] = spec.ExampleText
		}
		types = append(types, object{"type": spec.Name, "purpose": spec.Purpose, "hasText": spec.HasText,
			"richText": spec.RichText, "retypeable": colabschema.Retypeable(spec.Name), "props": spec.Props, "example": example})
	}
	return types
}

// List returns the blocks in the order of the page, each with its ID and depth;
// with all, the deleted ones too. Equal sibling positions go by ID, so a batch
// and its replay always list the same order.
func List(blocks map[string]any, all bool) []map[string]any {
	children := map[string][]object{}
	for id, value := range blocks {
		b := value.(object)
		if b["deleted"] != nil && !all {
			continue
		}
		row := maps.Clone(b)
		row["id"] = id
		if b["deleted"] == nil && colabschema.BlockHidden(blocks, id) {
			row["hidden"] = true
		}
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

// Complete fills in what a writer may leave out of a batch: the ID of a new
// block, and that written text links its bare URLs and, with markdown, reads its
// Markdown. What an op says itself stands.
func Complete(ops []any, markdown bool) error {
	for _, raw := range ops {
		op, ok := raw.(object)
		if !ok {
			return colabmodel.ErrInvalid
		}
		if op["op"] == "insert" {
			if _, exists := op["id"]; !exists {
				op["id"] = colabmodel.NewGeneratedID()
			}
			id, _ := op["id"].(string)
			if !colabmodel.ValidGeneratedID(id) {
				return colabmodel.ErrInvalid
			}
		}
		if !writesText(op) {
			continue
		}
		if _, ok := op["autolink"]; !ok {
			op["autolink"] = true
		}
		if _, ok := op["markdown"]; !ok && markdown {
			op["markdown"] = true
		}
	}
	return nil
}

// writesText reports an op with new text: a block's text, a replace or set, and
// a table's new or set cells.
func writesText(op object) bool {
	switch op["op"] {
	case "insert":
		_, text := op["text"]
		return text
	case "text":
		_, replace := op["replace"]
		_, set := op["set"]
		return replace || set
	case "table":
		_, cells := op["cells"]
		return op["action"] == "add-row" && cells || op["action"] == "set-cell"
	}
	return false
}

// IsReference reports a word that names a block in another way than by its ID:
// a topic code or a block's link.
func IsReference(value string) bool {
	return strings.HasPrefix(value, "T-") || strings.HasPrefix(value, blockLink)
}

// Resolve returns the ID of the block that value names on this page.
func Resolve(page string, blocks map[string]any, value string) (string, error) {
	if ref, ok := strings.CutPrefix(value, blockLink); ok {
		on, id, ok := strings.Cut(ref, "/")
		if !ok || !colabmodel.ValidGeneratedID(id) {
			return "", colabmodel.ErrInvalid
		}
		if on != page {
			return "", ErrNoBlock
		}
		return id, nil
	}
	if strings.HasPrefix(value, "T-") {
		for id, code := range colabschema.TopicCodes(blocks) {
			if code == value {
				return id, nil
			}
		}
		return "", ErrNoBlock
	}
	return value, nil
}

// ResolveOps puts IDs in the place of references. blocks are those of the page
// that the batch is prepared on. The ops went through Complete.
func ResolveOps(page string, blocks map[string]any, ops []any) error {
	for _, raw := range ops {
		op := raw.(object)
		for _, field := range []string{"id", "parent", "after", "row", "through"} {
			if field == "id" && op["op"] == "insert" || field == "row" && op["action"] == "add-row" {
				continue
			}
			value, _ := op[field].(string)
			if IsReference(value) {
				id, err := Resolve(page, blocks, value)
				if err != nil {
					return err
				}
				op[field] = id
			}
		}
	}
	return nil
}
