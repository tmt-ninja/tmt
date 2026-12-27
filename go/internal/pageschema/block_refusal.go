package colabschema

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"
)

// BlockRefused names what a block batch could not apply. Operation counts
// from 1; it is 0 when the batch as a whole is refused. Nothing was written.
type BlockRefused struct {
	Operation    int
	Op, ID       string
	Code, Reason string
}

func (e *BlockRefused) Error() string {
	where := "The batch was refused"
	if e.Operation > 0 {
		where = fmt.Sprintf("Operation %d (%s) was refused", e.Operation, strings.TrimSpace(e.Op+" "+e.ID))
	}
	return where + ": " + e.Reason + ". Nothing was written."
}

func (e *BlockRefused) Unwrap() error { return ErrInvalid }

func refuse(reason string) error {
	return &BlockRefused{Code: "COLAB_INPUT_INVALID", Reason: reason}
}

func notFound(id string) error {
	return &BlockRefused{Code: "COLAB_BLOCK_NOT_FOUND", Reason: "the page has no block " + id}
}

// onlyKeys names the fields an operation does not take.
func onlyKeys(op fieldsMap, allowed string) error {
	if keysOf(op, allowed) {
		return nil
	}
	names := strings.Fields(allowed)
	var unknown []string
	for _, k := range slices.Sorted(maps.Keys(op)) {
		if !slices.Contains(names, k) {
			unknown = append(unknown, fmt.Sprintf("%q", k))
		}
	}
	return refuse("it does not take " + strings.Join(unknown, ", ") + "; it takes " + strings.Join(names[1:], ", "))
}

// refuseOp places a failed operation in its batch.
func refuseOp(number int, op fieldsMap, err error) error {
	refused := BlockRefused{Code: "COLAB_INPUT_INVALID", Reason: "a value is missing or outside what the operation takes"}
	var known *BlockRefused
	if errors.As(err, &known) {
		refused = *known
	} else if !errors.Is(err, ErrInvalid) {
		return err
	}
	refused.Operation, refused.Op, refused.ID = number, stringOf(op["op"]), stringOf(op["id"])
	return &refused
}

// titlePoints is the length of a question's title, or 0 for another block.
func titlePoints(block fieldsMap) int {
	if block["type"] != "question" {
		return 0
	}
	return utf8.RuneCountInString(stringOf(obj(block["text"])["s"]))
}

// BlockHidden reports a block the page does not draw: it or a block it is
// under is deleted. A hidden child keeps its own state for a restore.
func BlockHidden(blocks map[string]any, id string) bool {
	for range len(blocks) {
		block := obj(blocks[id])
		if has(block, "deleted") {
			return true
		}
		if id = stringOf(block["parent"]); id == "" || id == blockRoot {
			return false
		}
	}
	return false
}
