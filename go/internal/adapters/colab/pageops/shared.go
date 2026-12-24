package pageops

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// MostOps is how many operations one batch takes.
const MostOps = 256

// MostBytes is the most that one batch may take as JSON.
const MostBytes = 1 << 20

// readBytes is how much of a page one answer holds, as JSON. More than that does
// not fit into what an agent can take in at once.
const readBytes = 60_000

// outlineWords is how much of a block's text an outline shows, in characters.
const outlineWords = 80

var (
	// ErrQuote reports a quote that is not in the block, or more than once.
	ErrQuote = errors.New("the quoted words are not in the block exactly once")
	// ErrFrom reports a place to go on from that the page does not have.
	ErrFrom = errors.New("the page has no block to go on from")
)

// Reading is a page, or a part of it.
type Reading struct {
	Title    string           `json:"title"`
	Revision uint64           `json:"revision"`
	Right    string           `json:"right"`
	Blocks   []map[string]any `json:"blocks"`
	Comments []Thread         `json:"comments,omitempty"`
	// Outline says that Blocks has only the first words of each block, and the
	// number of its conversations. Next is the block that an outline goes on from.
	Outline bool   `json:"outline,omitempty"`
	Next    string `json:"next,omitempty"`
}

// Read returns the page, or the named blocks with what is in them. What is too
// large for one answer comes as an outline, from a block on if one is named.
func Read(ctx context.Context, v Visit, names []string, from string) (*Reading, error) {
	p, err := v.Read(ctx)
	if err != nil {
		return nil, err
	}
	rows := List(p.Blocks, false)
	if len(names) > 0 {
		if rows, err = named(p, rows, names); err != nil {
			return nil, err
		}
	}
	r := &Reading{Revision: p.Revision, Right: "view", Blocks: rows, Comments: []Thread{}}
	r.Title, _ = p.Meta["title"].(string)
	if v.Edits() {
		r.Right = "edit"
	}
	shown := map[string]bool{}
	for _, row := range rows {
		shown[row["id"].(string)] = true
	}
	about := map[string]int{}
	for _, t := range p.Threads {
		if shown[t.Block] {
			r.Comments = append(r.Comments, t)
			about[t.Block]++
		}
	}
	raw, err := json.Marshal(r)
	if err != nil {
		return nil, err
	}
	// One block that was asked for by name comes whole, whatever its size.
	if from == "" && (len(raw) <= readBytes || len(names) == 1 && len(rows) == 1) {
		return r, nil
	}
	r.Outline, r.Comments = true, nil
	return r, r.outline(from, about)
}

// named are the rows of these blocks and of those under them.
func named(p *Page, rows []map[string]any, names []string) ([]map[string]any, error) {
	want := map[string]bool{}
	for _, name := range names {
		id, err := Resolve(p.ID, p.Blocks, name)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(rows, func(row object) bool { return row["id"] == id }) {
			return nil, ErrNoBlock
		}
		want[id] = true
	}
	return slices.DeleteFunc(rows, func(row object) bool {
		id, parent := row["id"].(string), row["parent"].(string)
		want[id] = want[id] || want[parent] // a row comes after its parent
		return !want[id]
	}), nil
}

func (r *Reading) outline(from string, about map[string]int) error {
	rows := r.Blocks
	if from != "" {
		at := slices.IndexFunc(rows, func(row object) bool { return row["id"] == from })
		if at < 0 {
			return ErrFrom
		}
		rows = rows[at:]
	}
	r.Blocks = []map[string]any{}
	size := 0
	for _, row := range rows {
		short := object{"id": row["id"], "type": row["type"], "depth": row["depth"]}
		if words := firstWords(row); words != "" {
			short["starts"] = words
		}
		if n := about[row["id"].(string)]; n > 0 {
			short["comments"] = n
		}
		raw, err := json.Marshal(short)
		if err != nil {
			return err
		}
		if size += len(raw) + 1; size > readBytes {
			r.Next = row["id"].(string)
			return nil
		}
		r.Blocks = append(r.Blocks, short)
	}
	return nil
}

func firstWords(row object) string {
	words := []rune(textOf(row))
	if len(words) > outlineWords {
		return string(words[:outlineWords]) + "…"
	}
	return string(words)
}

func textOf(block object) string {
	text, _ := block["text"].(object)
	s, _ := text["s"].(string)
	return s
}

// Edited is what became of a batch.
type Edited struct {
	Revision uint64              `json:"revision"`
	BlockIDs []string            `json:"blockIds"`
	Ops      []map[string]string `json:"ops"`
	Dropped  []map[string]any    `json:"droppedHunks"`
}

// Edit makes a batch of operations on blocks: all of them, or none. The numbers
// in ops are json.Number.
func Edit(ctx context.Context, v Visit, ops []any) (*Edited, error) {
	if !v.Edits() {
		return nil, ErrViewOnly
	}
	if raw, err := json.Marshal(ops); err != nil || len(ops) == 0 || len(ops) > MostOps || len(raw) > MostBytes {
		return nil, colabmodel.ErrInvalid
	}
	if err := Complete(ops, true); err != nil {
		return nil, err
	}
	for _, raw := range ops {
		if op := raw.(object); op["op"] == "table" && op["action"] == "add-row" && op["row"] == nil {
			op["row"] = colabmodel.NewGeneratedID()
		}
	}
	p, err := v.Read(ctx)
	if err != nil {
		return nil, err
	}
	if err = ResolveOps(p.ID, p.Blocks, ops); err != nil {
		return nil, err
	}
	revision, receipt, err := v.Edit(ctx, p.Revision, object{"kind": "blocks", "action": "block.batch", "body": object{"ops": ops}})
	if err != nil {
		return nil, err
	}
	return &Edited{revision, NewBlocks(receipt), receipt.Ops, receipt.Dropped}, nil
}

// NewBlocks are the blocks and table rows that a batch made.
func NewBlocks(receipt colabschema.BlockReceipt) []string {
	ids := []string{}
	for _, op := range receipt.Ops {
		if op["op"] == "insert" || op["op"] == "table.add-row" {
			ids = append(ids, op["id"])
		}
	}
	return ids
}

// Commented names a stored comment and its conversation.
type Commented struct {
	Thread  string `json:"thread"`
	Comment string `json:"comment"`
}

// Say answers in a conversation, or begins one on a block, about words in it if
// quote has some.
func Say(ctx context.Context, v Visit, thread, block, quote, text string) (*Commented, error) {
	if !v.Edits() {
		return nil, ErrViewOnly
	}
	if strings.TrimSpace(text) == "" || (thread == "") == (block == "") || thread != "" && quote != "" {
		return nil, ErrInvalid
	}
	c := Written{Thread: thread, Text: text}
	if block != "" {
		p, err := v.Read(ctx)
		if err != nil {
			return nil, err
		}
		if c.Block, err = Resolve(p.ID, p.Blocks, block); err != nil {
			return nil, err
		}
		on, _ := p.Blocks[c.Block].(object)
		if on == nil {
			return nil, ErrNoBlock
		}
		if quote != "" {
			all := textOf(on)
			if strings.Count(all, quote) != 1 {
				return nil, ErrQuote
			}
			before, after, _ := strings.Cut(all, quote)
			c.Quote, c.Before, c.After = quote, lastOf(before), firstOf(after)
		}
	}
	id := colabmodel.NewGeneratedID()
	if err := v.Comment(ctx, id, c); err != nil {
		return nil, err
	}
	if thread == "" {
		thread = id
	}
	return &Commented{thread, id}, nil
}

// beside is how many characters next to a quote go with it.
const beside = 32

func firstOf(s string) string {
	r := []rune(s)
	return string(r[:min(len(r), beside)])
}

func lastOf(s string) string {
	r := []rune(s)
	return string(r[max(0, len(r)-beside):])
}

// VisitorTypes is Types without what a visitor may not make.
func VisitorTypes() []map[string]any {
	return slices.DeleteFunc(Types(), func(t object) bool { return !colabschema.GuestMakes(t["type"].(string)) })
}
