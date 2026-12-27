package pageops

import (
	"errors"
	"reflect"
	"testing"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

const (
	page  = "10000000-0000-4000-8000-000000000001"
	other = "10000000-0000-4000-8000-000000000002"
	first = "20000000-0000-4000-8000-000000000001"
	child = "20000000-0000-4000-8000-000000000002"
	last  = "20000000-0000-4000-8000-000000000003"
	gone  = "20000000-0000-4000-8000-000000000004"
	under = "20000000-0000-4000-8000-000000000005"
)

func blocks() object {
	block := func(parent, pos string) object {
		return object{"type": "paragraph", "parent": parent, "pos": pos, "props": object{}, "text": object{"s": "x", "marks": []any{}}}
	}
	trashed := block("root", "c")
	trashed["deleted"] = object{"timeMs": "1"}
	return object{last: block("root", "b"), first: block("root", "b"), child: block(first, "z"), gone: trashed, under: block(gone, "a")}
}

func TestListIsTheOrderOfThePage(t *testing.T) {
	list := func(all bool) (ids []string, depths []int, hidden []string) {
		for _, row := range List(blocks(), all) {
			ids, depths = append(ids, row["id"].(string)), append(depths, row["depth"].(int))
			if row["hidden"] == true {
				hidden = append(hidden, row["id"].(string))
			}
		}
		return
	}
	ids, depths, hidden := list(false)
	if !reflect.DeepEqual(ids, []string{first, child, last}) || !reflect.DeepEqual(depths, []int{0, 1, 0}) || hidden != nil {
		t.Fatal(ids, depths, hidden)
	}
	ids, depths, hidden = list(true)
	if !reflect.DeepEqual(ids, []string{first, child, last, gone, under}) || !reflect.DeepEqual(depths, []int{0, 1, 0, 0, 1}) || !reflect.DeepEqual(hidden, []string{under}) {
		t.Fatal(ids, depths, hidden)
	}
	// The rows are the caller's: the page does not change with them.
	page := blocks()
	List(page, true)[0]["type"] = "quote"
	if !reflect.DeepEqual(page, blocks()) {
		t.Fatal(page)
	}
}

func TestCompleteFillsInOnlyWhatIsLeftOut(t *testing.T) {
	ops := []any{
		object{"op": "insert", "type": "divider"},
		object{"op": "insert", "id": first, "text": "a", "markdown": false},
		object{"op": "text", "id": first, "set": "a", "autolink": false},
		object{"op": "text", "id": first, "format": object{}},
		object{"op": "table", "id": first, "action": "set-cell"},
		object{"op": "table", "id": first, "action": "remove-row"},
		object{"op": "delete", "id": first},
	}
	if err := Complete(ops, true); err != nil {
		t.Fatal(err)
	}
	made := ops[0].(object)
	if id, _ := made["id"].(string); !colabmodel.ValidGeneratedID(id) {
		t.Fatal(made)
	}
	delete(made, "id")
	want := []any{
		object{"op": "insert", "type": "divider"},
		object{"op": "insert", "id": first, "text": "a", "markdown": false, "autolink": true},
		object{"op": "text", "id": first, "set": "a", "markdown": true, "autolink": false},
		object{"op": "text", "id": first, "format": object{}},
		object{"op": "table", "id": first, "action": "set-cell", "markdown": true, "autolink": true},
		object{"op": "table", "id": first, "action": "remove-row"},
		object{"op": "delete", "id": first},
	}
	if !reflect.DeepEqual(ops, want) {
		t.Fatalf("%v", ops)
	}
	plain := []any{object{"op": "text", "id": first, "set": "a"}}
	if err := Complete(plain, false); err != nil || !reflect.DeepEqual(plain[0], object{"op": "text", "id": first, "set": "a", "autolink": true}) {
		t.Fatal(plain, err)
	}
	for _, bad := range []any{"insert", nil, object{"op": "insert", "id": "mine"}, object{"op": "insert", "id": nil}} {
		if err := Complete([]any{bad}, true); !errors.Is(err, colabmodel.ErrInvalid) {
			t.Errorf("%v: %v", bad, err)
		}
	}
}

func TestReferencesReachOnlyThisPage(t *testing.T) {
	page1 := blocks()
	page1[last].(object)["type"] = "heading"
	page1[last].(object)["props"] = object{"topic": true, "code": "T-ABCD"}
	if codes := colabschema.TopicCodes(page1); codes[last] != "T-ABCD" {
		t.Fatal(codes)
	}
	link := "colab://block/" + page + "/" + first
	ops := []any{
		object{"op": "move", "id": "T-ABCD", "parent": link, "after": child},
		object{"op": "insert", "id": first, "after": "T-ABCD"},
		object{"op": "table", "id": link, "action": "add-row", "row": "T-ABCD"},
		object{"op": "text", "id": first, "set": "T-ABCD"},
	}
	if err := ResolveOps(page, page1, ops); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ops, []any{
		object{"op": "move", "id": last, "parent": first, "after": child},
		object{"op": "insert", "id": first, "after": last},
		object{"op": "table", "id": first, "action": "add-row", "row": "T-ABCD"},
		object{"op": "text", "id": first, "set": "T-ABCD"},
	}) {
		t.Fatal(ops)
	}
	for ref, want := range map[string]error{
		"colab://block/" + other + "/" + first: ErrNoBlock,
		"T-FFFF":                               ErrNoBlock,
		"colab://block/" + page:                colabmodel.ErrInvalid,
		"colab://block/" + page + "/x":         colabmodel.ErrInvalid,
	} {
		if err := ResolveOps(page, page1, []any{object{"op": "delete", "id": ref}}); !errors.Is(err, want) {
			t.Errorf("%s: %v", ref, err)
		}
	}
}

func TestEveryTypeHasItsExample(t *testing.T) {
	types := Types()
	if len(types) != len(colabschema.BlockCatalog()) {
		t.Fatal(len(types))
	}
	for i, spec := range colabschema.BlockCatalog() {
		example := types[i]["example"].(object)
		if types[i]["type"] != spec.Name || (example["props"] != nil) != (spec.ExampleProps != "") || (example["text"] != nil) != (spec.ExampleText != "") {
			t.Errorf("%s: %v", spec.Name, types[i])
		}
	}
}
