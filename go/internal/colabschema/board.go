package colabschema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// The bounds of a whiteboard (#9466).
const (
	BoardItems     = 5000
	BoardItemBytes = 32 << 10
	BoardBytes     = 2 << 20
	BoardChangeOps = 3 * BoardItems // one drawing can take the place of a full board
)

// Board is what a whiteboard shows: its items by ID. An item is a JSON object.
type Board map[string]map[string]any

// BoardOp changes one item. Exactly one of its fields beside ID is set.
type BoardOp struct {
	ID string `json:"id"`
	// Put adds an item, or takes the place of one that is there.
	Put map[string]any `json:"put,omitempty"`
	// Set changes the named fields and leaves the others. Null removes one.
	Set map[string]any `json:"set,omitempty"`
	// Delete takes the item off the board; Restore brings it back.
	Delete  bool `json:"delete,omitempty"`
	Restore bool `json:"restore,omitempty"`
}

// BoardChange is what one tab sends. Its operations count one after another,
// on the board as it is when the change arrives.
type BoardChange struct {
	Number uint64    `json:"number"`
	Ops    []BoardOp `json:"ops"`
}

// AppliedBoardChange is a stored change as everybody gets it: whole items for
// put and restore, and nothing that did nothing.
type AppliedBoardChange struct {
	Revision uint64    `json:"revision"`
	Writer   string    `json:"writer"`
	Number   uint64    `json:"number"`
	Ops      []BoardOp `json:"ops"`
	// Agent names the agent that made it, and Undo is what takes it back. Others are
	// the things in it that a person had drawn.
	Agent  string    `json:"agent,omitempty"`
	Undo   []BoardOp `json:"undo,omitempty"`
	Others []string  `json:"others,omitempty"`
}

// BoardAuthor is who makes a change. The name is only to show.
type BoardAuthor struct {
	Name  string
	Guest bool
}

// BoardResult is a board after a change. Deleted holds the items that the
// change took off, and Restored names those that it brought back.
type BoardResult struct {
	Board    Board
	Deleted  Board
	Restored []string
	Ops      []BoardOp
}

var boardID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
var boardKey = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]{0,31}$`)
var boardOrder = regexp.MustCompile(`^[A-Za-z0-9]{1,128}$`)

// served are the fields that the serve alone writes.
var served = []string{"by", "guest"}

// workedOut are read from the drawing and would go stale if they were kept.
var workedOut = []string{"around", "over", "near"}

func whole(v any, low, high int64) bool {
	n, ok := v.(json.Number)
	if !ok {
		return false
	}
	i, err := n.Int64()
	return err == nil && i >= low && i <= high
}

func wholes(v any, count int, low, high int64) bool {
	list, ok := v.([]any)
	return ok && (count == 0 || len(list) == count) && !slices.ContainsFunc(list, func(v any) bool { return !whole(v, low, high) })
}

func short(v any, most int) bool {
	s, ok := v.(string)
	return ok && s != "" && len(s) <= most && utf8.ValidString(s)
}

const boardReach = 10_000_000 // no place is further out

// ValidBoardField checks a field that this version knows. One that it does not
// know is kept as it came.
func ValidBoardField(key string, v any) bool {
	id := func(v any) bool { s, _ := v.(string); return boardID.MatchString(s) }
	switch key {
	case "kind", "color", "shape":
		return short(v, 32)
	case "at":
		list, ok := v.([]any)
		return ok && len(list) == 4 && wholes(list[:2], 2, -boardReach, boardReach) && wholes(list[2:], 2, 0, boardReach)
	case "line":
		list, ok := v.([]any)
		return ok && len(list) >= 4 && len(list)%2 == 0 && wholes(v, 0, -2*boardReach, 2*boardReach)
	case "text":
		s, ok := v.(string)
		return ok && utf8.ValidString(s)
	case "name":
		return short(v, 255)
	case "file", "in", "from", "to":
		return id(v)
	case "groups":
		list, ok := v.([]any)
		return ok && len(list) > 0 && len(list) <= 16 && !slices.ContainsFunc(list, func(v any) bool { return !id(v) })
	case "order":
		s, _ := v.(string)
		return validBoardOrder(s)
	case "angle":
		return whole(v, 1, 359)
	case "fromAt", "toAt":
		return wholes(v, 2, 0, 1000)
	case "thick", "size":
		return whole(v, 1, 1000)
	case "hand", "wrap":
		return v == true
	}
	return boardKey.MatchString(key) && !slices.Contains(served, key) && !slices.Contains(workedOut, key)
}

// validBoardOrder takes only what the drawing component can sort: it draws
// nothing at all of a board that has another order. The first letter says how
// long the number is, and the fraction after it does not end in 0.
func validBoardOrder(s string) bool {
	if !boardOrder.MatchString(s) {
		return false
	}
	size := 0
	switch first := s[0]; {
	case first >= 'a':
		size = int(first-'a') + 2
	case first >= 'A':
		size = int('Z'-first) + 2
	}
	return size > 0 && len(s) >= size && (len(s) == size || s[len(s)-1] != '0') && s != "A"+strings.Repeat("0", 26)
}

func validBoardItem(id string, item map[string]any) error {
	if item["id"] != id || !boardID.MatchString(id) || !short(item["kind"], 32) || item["order"] == nil {
		return ErrInvalid
	}
	joined := (item["kind"] == "arrow" || item["kind"] == "line") && item["from"] != nil && item["to"] != nil
	if item["at"] == nil && !joined {
		return ErrInvalid
	}
	raw, err := json.Marshal(item)
	if err != nil {
		return ErrInvalid
	}
	if len(raw) > BoardItemBytes {
		return &BlockRefused{Code: "COLAB_CAPACITY", Reason: fmt.Sprintf("one thing on the board would take %d KiB and the limit is %d", len(raw)>>10+1, BoardItemBytes>>10)}
	}
	return nil
}

func copied(item map[string]any) map[string]any {
	next := make(map[string]any, len(item)+1)
	for key, v := range item {
		next[key] = v
	}
	return next
}

// ApplyBoardChange makes a change on a board, or refuses all of it. trash holds
// the deleted items that its operations restore. An operation on an item that
// is not there does nothing: somebody deleted it first.
func ApplyBoardChange(board, trash Board, ops []BoardOp, by BoardAuthor) (BoardResult, error) {
	r := BoardResult{Board: make(Board, len(board)+1), Deleted: Board{}}
	if len(ops) == 0 || len(ops) > BoardChangeOps {
		return r, ErrInvalid
	}
	for id, item := range board {
		r.Board[id] = item
	}
	for _, op := range ops {
		if err := r.apply(op, trash, by); err != nil {
			return BoardResult{}, err
		}
	}
	return r, nil
}

func (r *BoardResult) apply(op BoardOp, trash Board, by BoardAuthor) error {
	kinds := 0
	for _, set := range []bool{op.Put != nil, op.Set != nil, op.Delete, op.Restore} {
		if set {
			kinds++
		}
	}
	if kinds != 1 || !boardID.MatchString(op.ID) {
		return ErrInvalid
	}
	old := r.Board[op.ID]
	if old == nil && r.Deleted[op.ID] == nil && op.Put != nil && trash[op.ID] != nil {
		return nil // deleted: only restore brings it back
	}
	switch {
	case op.Delete:
		if old != nil {
			delete(r.Board, op.ID)
			r.Deleted[op.ID] = old
			r.Restored = slices.DeleteFunc(r.Restored, func(id string) bool { return id == op.ID })
			r.Ops = append(r.Ops, op)
		}
		return nil
	case op.Restore:
		back := r.Deleted[op.ID]
		if back == nil {
			back = trash[op.ID]
		}
		if old != nil || back == nil {
			return nil
		}
		if r.Deleted[op.ID] == nil {
			r.Restored = append(r.Restored, op.ID)
		}
		delete(r.Deleted, op.ID)
		r.Board[op.ID] = back
		r.Ops = append(r.Ops, BoardOp{ID: op.ID, Put: back})
		return nil
	case op.Put != nil:
		if r.Deleted[op.ID] != nil {
			return nil
		}
		next := copied(op.Put)
		for key, v := range next {
			if key != "id" && !ValidBoardField(key, v) {
				return ErrInvalid
			}
		}
		author(next, old, by)
		if next["order"] == nil {
			next["order"] = r.onTop()
		}
		if err := validBoardItem(op.ID, next); err != nil {
			return err
		}
		r.Board[op.ID] = next
		r.Ops = append(r.Ops, BoardOp{ID: op.ID, Put: next})
		return nil
	}
	set := map[string]any{}
	for key, v := range op.Set {
		if key == "id" || key == "kind" || slices.Contains(served, key) || !boardKey.MatchString(key) || v != nil && !ValidBoardField(key, v) {
			return ErrInvalid
		}
		if old != nil && !sameJSON(old[key], v) {
			set[key] = v
		}
	}
	if len(set) == 0 {
		return nil
	}
	next := copied(old)
	for key, v := range set {
		if v == nil {
			delete(next, key)
		} else {
			next[key] = v
		}
	}
	if by.Guest && next["guest"] == nil {
		next["guest"], set["guest"] = true, true
	}
	if err := validBoardItem(op.ID, next); err != nil {
		return err
	}
	r.Board[op.ID] = next
	r.Ops = append(r.Ops, BoardOp{ID: op.ID, Set: set})
	return nil
}

// onTop is an order after every other one. An order is a key as the drawing
// component makes them: a letter says how many digits its number has, more
// digits may follow, and keys compare as text.
func (r *BoardResult) onTop() string {
	top := ""
	for _, item := range r.Board {
		if order, _ := item["order"].(string); order > top {
			top = order
		}
	}
	const digits = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	if top < "a" {
		return "a0"
	}
	size := int(top[0]-'a') + 2
	if len(top) < size {
		return top + "V"
	}
	number := []byte(top[:size])
	for i := size - 1; i > 0; i-- {
		if at := strings.IndexByte(digits, number[i]); at < len(digits)-1 {
			number[i] = digits[at+1]
			return string(number)
		}
		number[i] = '0'
	}
	if number[0] == 'z' {
		return top + "V"
	}
	number[0]++
	return string(number) + "0"
}

// author keeps who drew an item first, and that a guest had a hand in it.
func author(next, old map[string]any, by BoardAuthor) {
	if name := by.Name; old != nil {
		if old["by"] != nil {
			next["by"] = old["by"]
		}
	} else if name != "" {
		next["by"] = name
	}
	if by.Guest || old != nil && old["guest"] != nil {
		next["guest"] = true
	}
}

func sameJSON(a, b any) bool {
	left, err := json.Marshal(a)
	if err != nil {
		return false
	}
	right, err := json.Marshal(b)
	return err == nil && bytes.Equal(left, right)
}

// WithinBoardLimits refuses a board that is too large.
func WithinBoardLimits(items, size int) error {
	if items > BoardItems {
		return &BlockRefused{Code: "COLAB_CAPACITY", Reason: fmt.Sprintf("the board would hold %d things and the limit is %d; delete some, or use a new thread's board", items, BoardItems)}
	}
	if size > BoardBytes {
		return &BlockRefused{Code: "COLAB_CAPACITY", Reason: fmt.Sprintf("the board would be larger than %d MiB; delete some long pen lines, or use a new thread's board", BoardBytes>>20)}
	}
	return nil
}
