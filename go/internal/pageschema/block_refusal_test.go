package colabschema

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestBlockBatchNamesTheOperationItRefuses(t *testing.T) {
	key := func(n int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012x", n) }
	text := func(s string) fieldsMap { return fieldsMap{"s": s, "marks": []any{}} }
	long := strings.Repeat("q", questionTitlePoints+1)
	base := fieldsMap{
		key(1): fieldsMap{"type": "card", "parent": "root", "pos": "a1", "props": fieldsMap{}},
		key(2): fieldsMap{"type": "paragraph", "parent": key(1), "pos": "a1", "props": fieldsMap{}, "text": text("one one")},
		// From before questions had a title limit (#7436).
		key(3): fieldsMap{"type": "question", "parent": key(1), "pos": "a2", "props": fieldsMap{}, "text": text(long)},
		key(4): fieldsMap{"type": "divider", "parent": "root", "pos": "a2", "props": fieldsMap{}},
	}
	if err := ValidateBlocks(base); err != nil {
		t.Fatal(err)
	}
	apply := func(ops ...any) (fieldsMap, error) {
		return applyBlocks(base, fieldsMap{"ops": ops}, fieldsMap{}, fieldsMap{"timeMs": json.Number("100")}, nil)
	}
	remove := func(n int) fieldsMap { return fieldsMap{"op": "delete", "id": key(n)} }

	// A card goes with its children in any order, whatever they hold.
	for _, order := range [][]any{{remove(1), remove(2), remove(3)}, {remove(3), remove(2), remove(1)}, {remove(1)}} {
		next, err := apply(order...)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range []int{1, 2, 3} {
			if !BlockHidden(next, key(n)) {
				t.Fatal("a block under a deleted card is still shown", n)
			}
		}
		if BlockHidden(next, key(4)) {
			t.Fatal("hid another block")
		}
	}
	for _, op := range []fieldsMap{
		{"op": "move", "id": key(3), "parent": "root"},
		{"op": "text", "id": key(3), "set": long[1:], "base": long},
	} {
		if _, err := apply(op); err != nil {
			t.Fatal("a title from before the limit stays editable", op, err)
		}
	}

	for _, c := range []struct {
		op           fieldsMap
		code, reason string
	}{
		{fieldsMap{"op": "insert", "id": key(9), "type": "paragraph", "before": key(2)}, "COLAB_INPUT_INVALID", `"before"`},
		{fieldsMap{"op": "delete", "id": key(2), "why": "done"}, "COLAB_INPUT_INVALID", `"why"`},
		{remove(9), "COLAB_BLOCK_NOT_FOUND", key(9)},
		{fieldsMap{"op": "insert", "id": key(9), "type": "paragraph", "parent": key(8)}, "COLAB_BLOCK_NOT_FOUND", key(8)},
		{fieldsMap{"op": "insert", "id": key(9), "type": "paragraph", "after": key(2)}, "COLAB_BLOCK_BAD_AFTER", key(2)},
		{fieldsMap{"op": "text", "id": key(2), "replace": fieldsMap{"find": "two", "with": "x"}}, "COLAB_BLOCK_TEXT_NOT_FOUND", "not in the block"},
		{fieldsMap{"op": "text", "id": key(2), "replace": fieldsMap{"find": "one", "with": "x"}}, "COLAB_BLOCK_TEXT_AMBIGUOUS", "2 times"},
		{fieldsMap{"op": "text", "id": key(3), "set": long + "q", "base": long}, "COLAB_INPUT_INVALID", "at most 200"},
		{fieldsMap{"op": "insert", "id": key(9), "type": "question", "text": long, "props": fieldsMap{"description": "d"}}, "COLAB_INPUT_INVALID", "at most 200"},
		{fieldsMap{"op": "vanish", "id": key(2)}, "COLAB_INPUT_INVALID", "vanish"},
		{fieldsMap{"op": "props", "id": key(2), "set": fieldsMap{"tone": "loud"}}, "COLAB_INPUT_INVALID", "paragraph"},
	} {
		next, err := apply(remove(4), c.op)
		var refused *BlockRefused
		if next != nil || !errors.As(err, &refused) || !errors.Is(err, ErrInvalid) {
			t.Fatal(c.op, err)
		}
		if refused.Operation != 2 || refused.ID != c.op["id"] || refused.Code != c.code || !strings.Contains(err.Error(), c.reason) {
			t.Errorf("%v: %s %v", c.op, refused.Code, err)
		}
	}
	if has(obj(base[key(1)]), "deleted") || has(obj(base[key(4)]), "deleted") {
		t.Fatal("a refused batch changed the page")
	}
}
