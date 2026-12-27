package boardowner

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// DrawOp is one thing that an agent does on a board. Exactly one of its fields
// beside ID is set.
type DrawOp struct {
	ID     string         `json:"id"`
	Put    map[string]any `json:"put,omitempty"`
	Set    map[string]any `json:"set,omitempty"`
	Remove bool           `json:"remove,omitempty"`
}

// Drawn is a change that an agent made.
type Drawn struct {
	Revision uint64 `json:"revision"`
	// Items are the things that it added or changed, as Words has them.
	Items []map[string]any `json:"items"`
	// Removed names what went: also the arrows that held on to a removed thing.
	Removed []string `json:"removed"`
}

var (
	drawID     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	drawKinds  = []string{"box", "note", "words", "arrow", "line", "frame", "picture", "mark"}
	drawColors = []string{"ink", "red", "orange", "green", "blue", "purple"}
)

func wrong(format string, a ...any) error {
	return &colabschema.BlockRefused{Code: "COLAB_INVALID", Reason: fmt.Sprintf(format, a...)}
}

// Draw makes an agent's change: all of it or none, on the board as it is now.
func (b *Board) Draw(ctx context.Context, from *Sub, ops []DrawOp, at uint64) (*Drawn, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	plan, removed, err := planned(b.now.items, ops, from.Name)
	if err != nil {
		return nil, err
	}
	if err = b.keepsDeleted(ctx, from, ops, at); err != nil {
		return nil, err
	}
	last, _ := b.writer(from.Writer)
	if err = b.change(ctx, from, colabschema.BoardChange{Number: last.Number + 1, Ops: plan}, at); err != nil {
		return nil, err
	}
	d := &Drawn{Revision: b.now.revision, Items: []map[string]any{}, Removed: removed}
	for _, i := range Words(b.now.items) {
		if slices.ContainsFunc(plan, func(op colabschema.BoardOp) bool { return op.ID == i["id"] }) {
			d.Items = append(d.Items, i)
		}
	}
	return d, nil
}

// keepsDeleted refuses an agent's new thing under the id of a deleted one that a
// person drew: that one could not be brought back any more.
func (b *Board) keepsDeleted(ctx context.Context, by *Sub, ops []DrawOp, at uint64) error {
	var puts []colabschema.BoardOp
	for _, op := range ops {
		if op.Put != nil {
			puts = append(puts, colabschema.BoardOp{ID: op.ID, Put: op.Put})
		}
	}
	trash, err := b.trash(ctx, puts, at)
	if err != nil {
		return err
	}
	agents := b.agents(by)
	for n, op := range ops {
		if old := trash[op.ID]; op.Put != nil && b.now.items[op.ID] == nil && old != nil && !agents[old["by"]] {
			return wrong("operation %d (%q): something that a person drew had this id and was removed; use another id, so that it can still come back", n+1, op.ID)
		}
	}
	return nil
}

// planned turns what an agent wrote into operations on the board: with a place
// for what has none, and with a sentence for what is wrong. It touches only the
// things that the agent named, and arrows of its own.
func planned(board colabschema.Board, ops []DrawOp, agent string) (out []colabschema.BoardOp, removed []string, err error) {
	if len(ops) == 0 {
		return nil, nil, wrong("the file has no operation; it is a JSON list such as [{\"id\":\"a\",\"put\":{\"kind\":\"box\",\"text\":\"Page\"}}]")
	}
	next := maps.Clone(board)
	if next == nil {
		next = colabschema.Board{}
	}
	named, removed := map[string]bool{}, []string{}
	for n, op := range ops {
		where := fmt.Sprintf("operation %d", n+1)
		if !drawID.MatchString(op.ID) {
			return nil, nil, wrong("%s needs an \"id\" of up to 64 letters, digits, - or _", where)
		}
		where += fmt.Sprintf(" (%q)", op.ID)
		if named[op.ID] {
			return nil, nil, wrong("%s: another operation has this id already; put all that you change on one thing in one", where)
		}
		named[op.ID] = true
		kinds := 0
		for _, given := range []bool{op.Put != nil, op.Set != nil, op.Remove} {
			if given {
				kinds++
			}
		}
		if kinds != 1 {
			return nil, nil, wrong("%s needs one of \"put\", \"set\" and \"remove\": true", where)
		}
		old := next[op.ID]
		if op.Put == nil && old == nil {
			return nil, nil, wrong("%s: it is not on the board; read the board again", where)
		}
		if op.Remove {
			delete(next, op.ID)
			removed = append(removed, op.ID)
			out = append(out, colabschema.BoardOp{ID: op.ID, Delete: true})
			continue
		}
		var i item
		if op.Put != nil {
			i = maps.Clone(op.Put)
			i["id"] = op.ID
			if i["color"] == nil && old == nil && i["kind"] != "note" {
				i["color"] = "blue" // so that a person sees whose it is
			}
			if i["color"] == "ink" {
				delete(i, "color")
			}
		} else {
			if op.Set["kind"] != nil || op.Set["id"] != nil {
				return nil, nil, wrong("%s: \"set\" changes neither \"id\" nor \"kind\"; use \"put\" for another thing in its place", where)
			}
			i = maps.Clone(old)
			for key, v := range op.Set {
				if v == nil || key == "color" && v == "ink" {
					delete(i, key)
				} else {
					i[key] = v
				}
			}
			// Joined to something else or put elsewhere, it is a new straight line.
			if joins(i) && op.Set["line"] == nil && (op.Set["from"] != nil || op.Set["to"] != nil || op.Set["at"] != nil) {
				for _, key := range []string{"line", "fromAt", "toAt"} {
					delete(i, key)
				}
			}
		}
		if err = sound(where, i, old, op); err != nil {
			return nil, nil, err
		}
		next[op.ID] = i
		out = append(out, colabschema.BoardOp{ID: op.ID, Put: i})
	}
	for _, op := range out {
		i := next[op.ID]
		if i == nil || !joins(i) {
			continue
		}
		for _, end := range []string{"from", "to"} {
			if i[end] != nil && next[text(i, end)] == nil {
				return nil, nil, wrong("the %s %q goes %s %q, which is not on the board", text(i, "kind"), op.ID, end, text(i, end))
			}
		}
		if i["at"] == nil && (i["from"] == nil || i["to"] == nil) {
			return nil, nil, wrong("the %s %q needs \"from\" and \"to\", or \"at\" and \"line\"", text(i, "kind"), op.ID)
		}
	}
	// An arrow to a thing that is gone says nothing any more.
	for _, i := range inOrder(next) {
		id := text(i, "id")
		if joins(i) && !named[id] && (slices.Contains(removed, text(i, "from")) || slices.Contains(removed, text(i, "to"))) {
			if by := text(i, "by"); by != agent {
				return nil, nil, wrong("the %s %q, which %s drew, holds on to what you remove; remove it as well, or join it to another thing", text(i, "kind"), id, cmp.Or(by, "somebody else"))
			}
			delete(next, id)
			removed = append(removed, id)
			out = append(out, colabschema.BoardOp{ID: id, Delete: true})
		}
	}
	// In the order of the file, on top of what is there.
	all := inOrder(board)
	all = slices.DeleteFunc(all, func(i item) bool { return next[text(i, "id")] == nil || named[text(i, "id")] })
	for _, op := range out {
		if op.Put != nil {
			all = append(all, op.Put)
		}
	}
	for id, at := range placed(all) {
		next[id]["at"] = at.list()
	}
	for n, op := range ops {
		if op.Set == nil {
			continue
		}
		// Only what differs, so that what a person changes meanwhile stays.
		set, old, now := map[string]any{}, board[op.ID], out[n].Put
		for key, v := range now {
			if !same(old[key], v) {
				set[key] = v
			}
		}
		for key := range old {
			if _, stays := now[key]; !stays {
				set[key] = nil
			}
		}
		out[n] = colabschema.BoardOp{ID: op.ID, Set: set}
	}
	// A deleted thing keeps its id for some days, and only restore ends that. An
	// agent that draws again after an Undo uses the same ids.
	var again []colabschema.BoardOp
	for _, op := range out {
		if op.Put != nil && board[op.ID] == nil {
			again = append(again, colabschema.BoardOp{ID: op.ID, Restore: true})
		}
	}
	return append(again, out...), removed, nil
}

// sound says what is wrong with a thing in words. The rules of the record check
// it again.
func sound(where string, i, old item, op DrawOp) error {
	for _, key := range []string{"by", "guest", "around", "over", "near", "on", "part"} {
		if op.Put[key] != nil || op.Set[key] != nil {
			return wrong("%s: %q is worked out from the drawing; leave it out", where, key)
		}
	}
	if kind := text(i, "kind"); !slices.Contains(drawKinds, kind) && (old == nil || kind != old["kind"]) {
		return wrong("%s: \"kind\" is one of %s", where, strings.Join(drawKinds, ", "))
	}
	if i["kind"] == "mark" && i["line"] == nil {
		return wrong("%s: a mark is a pen line and needs \"line\"; a box or an arrow says more", where)
	}
	if i["kind"] == "picture" && i["file"] == nil {
		return wrong("%s: a picture cannot be added from here; only a person puts one on the board", where)
	}
	if color := i["color"]; color != nil && !slices.Contains(drawColors, text(i, "color")) && !same(color, old["color"]) {
		return wrong("%s: \"color\" is one of %s", where, strings.Join(drawColors, ", "))
	}
	if shape := i["shape"]; shape != nil && shape != "ellipse" && shape != "diamond" && !same(shape, old["shape"]) {
		return wrong("%s: \"shape\" is ellipse or diamond, and a box without it is a rectangle", where)
	}
	if v := i["at"]; v != nil {
		list, _ := v.([]any)
		if len(list) == 2 { // it moves, or only its corner is given
			was := roomed(old)
			if old == nil {
				was = roomed(i)
			}
			list = append(slices.Clone(list), was[2:]...)
			i["at"] = list
		}
		if len(list) != 4 || slices.ContainsFunc(list, func(v any) bool {
			n, ok := v.(json.Number)
			_, err := n.Int64()
			return !ok || err != nil
		}) || slices.ContainsFunc(list[2:], func(v any) bool { return strings.HasPrefix(string(v.(json.Number)), "-") }) {
			return wrong("%s: \"at\" is [x, y] or [x, y, width, height] in whole pixels, and neither width nor height is below 0", where)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(i)) {
		if v := i[key]; key != "id" && !same(v, old[key]) && !colabschema.ValidBoardField(key, v) {
			return wrong("%s: the board does not take this value of %q", where, key)
		}
	}
	if raw, err := json.Marshal(i); err != nil || len(raw) > colabschema.BoardItemBytes {
		return wrong("%s: one thing on a board takes at most %d KiB", where, colabschema.BoardItemBytes>>10)
	}
	return nil
}

func roomed(i item) []any {
	width, height := roomFor(i)
	return place{0, 0, width, height}.list()
}

func same(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// agents are the names of this agent and of those whose changes are still kept.
func (b *Board) agents(by *Sub) map[any]bool {
	agents := map[any]bool{by.Name: true}
	for _, c := range b.now.changes {
		if c.Agent != "" {
			agents[c.Agent] = true
		}
	}
	return agents
}

// others names the things in an agent's change that a person had drawn.
func (b *Board) others(by *Sub, ops []colabschema.BoardOp) (ids []string) {
	agents := b.agents(by)
	for _, op := range ops {
		if old := b.now.items[op.ID]; old != nil && !agents[old["by"]] && !slices.Contains(ids, op.ID) {
			ids = append(ids, op.ID)
		}
	}
	return ids
}

// undoOf is what takes a change back, on a board that it was made on.
func undoOf(before, after colabschema.Board, ops []colabschema.BoardOp) []colabschema.BoardOp {
	undo, done := []colabschema.BoardOp{}, map[string]bool{}
	for _, op := range ops {
		if done[op.ID] {
			continue
		}
		done[op.ID] = true
		old, now := before[op.ID], after[op.ID]
		switch {
		case old == nil && now != nil:
			undo = append(undo, colabschema.BoardOp{ID: op.ID, Delete: true})
		case old != nil && now == nil:
			undo = append(undo, colabschema.BoardOp{ID: op.ID, Restore: true})
		case old != nil:
			set := map[string]any{}
			for key := range now {
				if _, had := old[key]; !had && key != "guest" {
					set[key] = nil
				}
			}
			for key, v := range old {
				if !same(v, now[key]) {
					set[key] = v
				}
			}
			if len(set) > 0 && old["kind"] == now["kind"] {
				undo = append(undo, colabschema.BoardOp{ID: op.ID, Set: set})
			} else if len(set) > 0 {
				back := maps.Clone(old)
				delete(back, "by")
				delete(back, "guest")
				undo = append(undo, colabschema.BoardOp{ID: op.ID, Put: back})
			}
		}
	}
	return undo
}
