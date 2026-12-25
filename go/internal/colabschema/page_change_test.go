package colabschema

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math/rand"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// pageChangeVector is the file that Go and TypeScript share. Over has two
// changes of one text. Pages has changes of one page in their stored order.
type pageChangeVector struct {
	Over []struct {
		Name           string
		Text           string
		A, B           Delta
		AFirst         bool `json:"aFirst"`
		AOverB, BOverA Delta
		Result         string
	}
	Pages []struct {
		Name    string
		Page    PageState
		Changes []struct {
			Writer      string
			Attribution map[string]any
			Change      PageChange
			Refused     string
			Applied     *AppliedChange // as readers get it
		}
		Result PageState
		Trash  map[string]struct {
			HiddenBlock
			Block map[string]any
		}
	}
}

func spliced(t testing.TB, s string, d Delta) string {
	t.Helper()
	h, err := d.hunks(len([]rune(s)))
	if err != nil {
		t.Fatal(err, d, s)
	}
	return spliceText(plain(s), h)["s"].(string)
}

func asJSON(t testing.TB, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestPageChangesMatchTheSharedVectors(t *testing.T) {
	var corpus pageChangeVector
	readVector(t, "page-change-v1.json", &corpus)
	if len(corpus.Over) == 0 || len(corpus.Pages) == 0 {
		t.Fatal("missing page change vectors")
	}
	for _, c := range corpus.Over {
		a, b := c.A.Over(c.B, c.AFirst), c.B.Over(c.A, !c.AFirst)
		if asJSON(t, a) != asJSON(t, c.AOverB) || asJSON(t, b) != asJSON(t, c.BOverA) {
			t.Errorf("%s: %s and %s", c.Name, asJSON(t, a), asJSON(t, b))
		}
		for _, got := range []string{spliced(t, spliced(t, c.Text, c.A), b), spliced(t, spliced(t, c.Text, c.B), a)} {
			if got != c.Result {
				t.Errorf("%s: %q", c.Name, got)
			}
		}
	}
	for _, c := range corpus.Pages {
		p := newSmallOwner(c.Page)
		reader := maps.Clone(c.Page.Blocks)
		for i, change := range c.Changes {
			applied, err := p.change(change.Writer, change.Change, change.Attribution)
			if change.Refused != "" {
				if err == nil || !strings.Contains(err.Error(), change.Refused) {
					t.Errorf("%s: change %d gives %v", c.Name, i+1, err)
				}
				continue
			}
			if err != nil {
				t.Fatalf("%s: change %d: %v", c.Name, i+1, err)
			}
			if got, want := asJSON(t, applied.Shown()), asJSON(t, change.Applied); got != want {
				t.Errorf("%s: change %d is applied as\n%s, want\n%s", c.Name, i+1, got, want)
			}
			read(t, reader, *change.Applied)
		}
		if got, want := asJSON(t, p.page), asJSON(t, c.Result); got != want {
			t.Errorf("%s: the page is\n%s, want\n%s", c.Name, got, want)
		}
		if got, want := asJSON(t, reader), asJSON(t, c.Result.Blocks); got != want {
			t.Errorf("%s: a reader has\n%s, want\n%s", c.Name, got, want)
		}
		if len(p.trash) != len(c.Trash) {
			t.Errorf("%s: the trash has %d blocks", c.Name, len(p.trash))
		}
		for id, want := range c.Trash {
			if p.hidden[id] != want.HiddenBlock || asJSON(t, p.trash[id]) != asJSON(t, want.Block) {
				t.Errorf("%s: the trash has %s as %v %s", c.Name, id, p.hidden[id], asJSON(t, p.trash[id]))
			}
		}
	}
}

// read is all that a reader does with a change.
func read(t testing.TB, blocks map[string]any, c AppliedChange) {
	t.Helper()
	for _, op := range c.Ops {
		switch {
		case op.Hidden || op.ID == "meta" || op.ID == "html":
		case op.Gone:
			delete(blocks, op.ID)
		case op.Put != nil:
			blocks[op.ID] = op.Put
		default:
			next, err := withBlock(blocks, op.ID, func(b fieldsMap) error {
				return changeText(blocks, b, PageOp{ID: op.ID, Cell: op.Cell, Text: op.Text, Format: op.Format})
			})
			if err != nil {
				t.Fatal(err)
			}
			maps.Copy(blocks, next)
		}
	}
}

// smallOwner orders changes as an owner does, without storing them.
type smallOwner struct {
	page     PageState
	trash    map[string]any
	hidden   map[string]HiddenBlock
	changes  []AppliedChange
	revision uint64
	whole    bool // always reads the whole trash
}

func newSmallOwner(p PageState) *smallOwner {
	return &smallOwner{page: p, trash: map[string]any{}, hidden: map[string]HiddenBlock{}, revision: 1}
}

func (p *smallOwner) change(writer string, c PageChange, attribution map[string]any) (AppliedChange, error) {
	now, _ := jsonUint(attribution["timeMs"])
	for id, h := range p.hidden { // what is past its time is not there
		if h.Until > 0 && now > h.Until {
			delete(p.trash, id)
			delete(p.hidden, id)
		}
	}
	ops, err := Rebase(c.Ops, writer, p.changes[c.Base-1:], c.Follows)
	if err != nil {
		return AppliedChange{}, err
	}
	held := slices.ContainsFunc(slices.Collect(maps.Values(p.hidden)), func(h HiddenBlock) bool { return h.Until == 0 })
	names, whole := DeletedFor(p.page, ops, len(p.trash), held)
	whole = whole || p.whole || slices.ContainsFunc(names, func(id string) bool { return p.trash[id] != nil })
	var trash map[string]any
	if whole {
		trash = p.trash
	}
	r, err := ApplyChange(p.page, trash, ops, attribution)
	if err != nil {
		return AppliedChange{}, err
	}
	p.revision++
	if whole {
		p.trash, p.hidden = map[string]any{}, map[string]HiddenBlock{}
	}
	maps.Copy(p.trash, r.Off)
	maps.Copy(p.hidden, r.Hidden)
	p.page = r.Page
	applied := AppliedChange{Revision: p.revision, Writer: writer, Number: c.Number, Ops: r.Ops}
	p.changes = append(p.changes, applied)
	return applied, nil
}

func randomDelta(r *rand.Rand, length int, letter rune) Delta {
	var d Delta
	for at := 0; ; {
		keep := min(r.Intn(5), length-at)
		d = d.add(Step{Keep: keep})
		at += keep
		if r.Intn(2) == 0 {
			d = d.add(Step{Insert: string([]rune{letter, letter + 1}[:1+r.Intn(2)])})
		} else if at < length {
			n := min(1+r.Intn(3), length-at)
			d = d.add(Step{Delete: n})
			at += n
		}
		if at >= length || r.Intn(4) == 0 {
			return d
		}
	}
}

// Two changes of one text give the same text in either order.
func TestTwoChangesMeet(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for range 100_000 {
		base := make([]rune, r.Intn(12))
		for i := range base {
			base[i] = rune('0' + i%10)
		}
		a, b := randomDelta(r, len(base), 'a'), randomDelta(r, len(base), '😀')
		left := r.Intn(2) == 0
		one := spliced(t, spliced(t, string(base), a), b.Over(a, !left))
		two := spliced(t, spliced(t, string(base), b), a.Over(b, left))
		if one != two {
			t.Fatalf("%q a=%v b=%v left=%v: %q %q", string(base), a, b, left, one, two)
		}
	}
}

// textPage is a page for the test below: what a tab has once it moves letters as
// AppliedOp.To says.
type textPage map[string]string

func (p textPage) make(t testing.TB, op PageOp) {
	switch {
	case op.Split != nil:
		all := []rune(p[op.ID])
		p[op.Split.New] = string(all[op.Split.At:])
		p[op.ID] = string(all[:op.Split.At])
	case op.Text != nil:
		p[op.ID] = spliced(t, p[op.ID], op.Text)
	}
}

func (p textPage) take(t testing.TB, op AppliedOp) {
	if op.To != "" {
		at, moved := 0, 0
		for _, s := range op.Text {
			at, moved = at+s.Keep, moved+s.Delete
		}
		all := []rune(p[op.ID])
		if moved > 0 && at+moved != len(all) {
			t.Fatalf("%v is not the end of %q", op, p[op.ID])
		}
		if moved > 0 {
			p[op.To] = string(all[at:])
		}
	}
	p[op.ID] = spliced(t, p[op.ID], op.Text)
}

// Splits and typing of two people give the same blocks in either order, with
// each letter once (#9263).
func TestSplitsMeet(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	const block = "a"
	for run := range 100_000 {
		start := make([]rune, r.Intn(10))
		for i := range start {
			start[i] = rune('0' + i)
		}
		// change is up to three operations, each on what the last one left.
		change := func(new string, letter rune, deletes bool) (ops []PageOp) {
			p := textPage{block: string(start)}
			for n := range 1 + r.Intn(3) {
				ids := slices.Sorted(maps.Keys(p)) // also a block that this change made
				id := ids[r.Intn(len(ids))]
				length := len([]rune(p[id]))
				op := PageOp{ID: id}
				if r.Intn(2) == 0 {
					op.Split = &TextSplit{At: r.Intn(length + 1), New: fmt.Sprint(new, n)}
				} else if op.Text = randomDelta(r, length, letter); !deletes {
					op.Text = Delta{}.add(Step{Keep: r.Intn(length + 1)}).add(Step{Insert: string(letter)})
				}
				p.make(t, op)
				ops = append(ops, op)
			}
			return ops
		}
		deletes := r.Intn(2) == 0
		first, second := change("first", 'x', deletes), change("second", '😀', deletes)
		stored, tab := textPage{block: string(start)}, textPage{block: string(start)}
		var applied []AppliedOp
		for _, op := range first {
			if op.Split != nil {
				n := len([]rune(stored[op.ID]))
				if op.Split.At < n { // with nothing after it, nothing went anywhere
					applied = append(applied, AppliedOp{ID: op.ID, To: op.Split.New, Text: Delta{}.add(Step{Keep: op.Split.At}).add(Step{Delete: n - op.Split.At})})
				}
			} else if d := op.Text.trim(); len(d) > 0 {
				applied = append(applied, AppliedOp{ID: op.ID, Text: d})
			}
			stored.make(t, op)
		}
		moved, err := Rebase(second, "b", []AppliedChange{{Writer: "a", Ops: applied}}, true)
		if err != nil {
			t.Fatal(err)
		}
		for _, op := range moved {
			stored.make(t, op)
		}
		waiting := second
		for _, op := range second {
			tab.make(t, op)
		}
		for _, op := range applied {
			var rest []AppliedOp
			waiting, rest = Over(waiting, op, false)
			for _, one := range rest {
				tab.take(t, one)
			}
		}
		if asJSON(t, waiting) != asJSON(t, moved) {
			t.Fatal("the tab and the owner move the change differently")
		}
		maps.DeleteFunc(tab, func(_, s string) bool { return s == "" })
		maps.DeleteFunc(stored, func(_, s string) bool { return s == "" })
		if !maps.Equal(tab, stored) {
			t.Fatalf("run %d, %q: %s and %s give %v at the owner and %v at the tab", run, string(start), asJSON(t, first), asJSON(t, second), stored, tab)
		}
		if deletes {
			continue
		}
		want, got := slices.Clone(start), []rune{}
		for _, ops := range [][]PageOp{first, second} {
			for _, op := range ops {
				for _, s := range op.Text {
					want = append(want, []rune(s.Insert)...)
				}
			}
		}
		for _, s := range stored {
			got = append(got, []rune(s)...)
		}
		slices.Sort(want)
		slices.Sort(got)
		if string(got) != string(want) {
			t.Fatalf("run %d: %q became %v", run, string(start), stored)
		}
	}
}

// What others did can make a change larger, up to a bound that is counted while
// it is moved. A change at the bound is made on a page near its most blocks.
func TestAMovedChangeHasABound(t *testing.T) {
	who := fieldsMap{"writerId": testID(1), "timeMs": number(1)}
	const size = 60_000
	block := testID(1)
	blocks := fieldsMap{block: fieldsMap{"type": "paragraph", "parent": "root", "pos": "V", "props": fieldsMap{}, "text": plain(strings.Repeat("a", size))}}
	for n := range 1839 {
		blocks[testID(n+10)] = fieldsMap{"type": "paragraph", "parent": "root", "pos": fmt.Sprintf("a%05dV", n), "props": fieldsMap{}, "text": plain("word")}
	}
	var marks, typing []PageOp
	for n := range PageChangeOps {
		marks = append(marks, PageOp{ID: block, Format: &TextFormat{From: 0, To: size, Mark: "bold", Value: n%2 == 0}})
		var d Delta
		for range 128 {
			d = append(d, Step{Keep: 400}, Step{Insert: "y"})
		}
		typing = append(typing, PageOp{ID: block, Text: d})
	}
	for _, c := range []struct {
		name         string
		ops          []PageOp
		splits, kept int
		refused      bool
	}{
		{"one mark over 200 splits", marks[:1], 1, 200, false},
		{"256 marks over seven splits", marks, 1, 7, false},
		{"256 marks over eight splits", marks, 1, 8, true},
		{"256 marks over 200 changes of 256 splits", marks, 256, 200, true},
		{"long typing over 200 changes of 256 splits", typing, 256, 200, true},
	} {
		p := newSmallOwner(PageState{Meta: fieldsMap{"title": "P", "pageType": "blocks"}, Blocks: blocks})
		var since []AppliedChange
		at, id := size, 100_000
		for n := range c.kept {
			one := AppliedChange{Revision: uint64(n + 2), Writer: "a"}
			for range c.splits {
				id++
				one.Ops = append(one.Ops, AppliedOp{ID: block, To: testID(id), Text: Delta{{Keep: at - 1}, {Delete: 1}}})
				at--
			}
			since = append(since, one)
		}
		began := time.Now()
		ops, err := Rebase(c.ops, "b", since, true)
		moved := time.Since(began)
		if c.refused {
			var refused *BlockRefused
			if !errors.As(err, &refused) || refused.Code != "COLAB_CAPACITY" || len(ops) > 0 {
				t.Errorf("%s: %d operations, %v", c.name, len(ops), err)
			}
			t.Logf("%s: refused after %v", c.name, moved)
			continue
		}
		if err != nil || len(ops) != len(c.ops)*(c.splits*c.kept+1) {
			t.Errorf("%s: %d operations, %v", c.name, len(ops), err)
			continue
		}
		var cuts []PageOp
		for _, one := range since {
			for _, op := range one.Ops {
				cuts = append(cuts, PageOp{ID: block, Split: &TextSplit{At: op.Text[0].Keep, New: op.To}})
			}
		}
		made, err := ApplyChange(p.page, nil, cuts, who)
		if err != nil {
			t.Fatal(c.name, err)
		}
		began = time.Now()
		if _, err = ApplyChange(made.Page, nil, ops, who); err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		t.Logf("%s: %d operations, moved in %v and made in %v", c.name, len(ops), moved, time.Since(began))
	}
}

func TestAChangeThatRunsPastTheTextIsRefused(t *testing.T) {
	for _, d := range []Delta{{{Keep: 4}}, {{Delete: 4}}, {{Keep: 2}, {Delete: 2}}, {{Keep: -1}}, {{Delete: -1}}} {
		if _, err := d.hunks(3); !errors.Is(err, ErrDelta) {
			t.Error(d, err)
		}
	}
}

func testID(n int) string { return fmt.Sprintf("10000000-0000-4000-8000-%012d", n) }

func number(n uint64) json.Number { return json.Number(fmt.Sprint(n)) }

// randomPage has cards with blocks in them, tables, to-dos of an Ask, and
// blocks deleted at different times, also under deleted ones.
func randomPage(r *rand.Rand, now uint64) map[string]any {
	blocks := map[string]any{}
	parents := []string{blockRoot}
	for n := range 5 + r.Intn(20) {
		id, parent := testID(n), parents[r.Intn(len(parents))]
		b := fieldsMap{"type": "paragraph", "parent": parent, "pos": fmt.Sprintf("a%dV", n), "props": fieldsMap{}, "text": plain(fmt.Sprint("Text ", n))}
		switch kind := r.Intn(6); {
		case kind == 0 && parent == blockRoot:
			b["type"], b["props"] = "card", fieldsMap{}
			delete(b, "text")
			parents = append(parents, id)
		case kind == 1:
			b["type"], b["props"] = "todo", fieldsMap{"checked": false}
		case kind == 2:
			b["type"], b["props"] = "todo", fieldsMap{"checked": false, "thread": testID(900 + n)}
		}
		if r.Intn(3) == 0 {
			b["deleted"] = number(now - uint64(r.Intn(10*24))*3600*1000 - 1800*1000) // never just at the limit
		}
		blocks[id] = b
	}
	if err := ValidateBlocks(blocks); err != nil {
		panic(err)
	}
	return blocks
}

// What the trash drops is exactly what today's purge removes.
func TestTheTrashEndsWhenTodaysPurgeWould(t *testing.T) {
	const now = 1_900_000_000_000
	r := rand.New(rand.NewSource(7))
	for range 3000 {
		blocks := randomPage(r, now)
		hidden := HiddenBlocks(blocks)
		kept := PurgeBlocks(blocks, now, false)
		for id := range blocks {
			h, off := hidden[id]
			if off != BlockHidden(blocks, id) {
				t.Fatalf("%s off the page: %v\n%s", id, off, asJSON(t, blocks))
			}
			if gone := off && h.Until > 0 && now > h.Until; gone == (kept[id] != nil) {
				t.Fatalf("%s is past its time: %v\n%s", id, gone, asJSON(t, blocks))
			}
		}
	}
}

// A page that keeps its deleted blocks apart takes the same edits as today's,
// with the same result. Only a position may differ, next to deleted blocks.
func TestEditsWithATrashGiveTodaysPage(t *testing.T) {
	const start = 1_900_000_000_000
	r := rand.New(rand.NewSource(11))
	attribution := func(at uint64) map[string]any {
		return fieldsMap{"writerId": testID(1), "timeMs": number(at)}
	}
	done, refused := 0, 0
	for run := range 250 {
		today := fieldsMap{"html": "", "meta": fieldsMap{"title": "Page", "pageType": "blocks"}, "blocks": PurgeBlocks(randomPage(r, start), start, false)}
		r0 := ReplaceContent(PageState{}, nil, PageState{Meta: obj(today["meta"]), Blocks: obj(today["blocks"])})
		p := newSmallOwner(r0.Page)
		p.trash, p.hidden = r0.Off, r0.Hidden
		if p.trash == nil {
			p.trash = map[string]any{}
		}
		next := 100
		for range 40 {
			// Today's page loses what is past its time a little later.
			today["blocks"] = PurgeBlocks(obj(today["blocks"]), start+p.revision, false)
			ids := slices.Sorted(maps.Keys(obj(today["blocks"])))
			pick := func() string { return ids[r.Intn(len(ids))] }
			var ops []any
			for range 1 + r.Intn(3) {
				id := pick()
				switch r.Intn(9) {
				case 0, 1:
					ops = append(ops, fieldsMap{"op": "delete", "id": id})
				case 2:
					ops = append(ops, fieldsMap{"op": "restore", "id": id})
				case 3:
					next++
					ops = append(ops, fieldsMap{"op": "insert", "id": testID(next), "type": "heading", "props": fieldsMap{"topic": true}, "text": "Topic"})
				case 4:
					next++
					ops = append(ops, fieldsMap{"op": "insert", "id": testID(next), "type": "paragraph", "after": id, "text": "New"})
				case 5:
					ops = append(ops, fieldsMap{"op": "insert", "id": id, "type": "paragraph", "text": "Again"})
				case 6:
					ops = append(ops, fieldsMap{"op": "move", "id": id, "parent": pick()})
				case 7:
					ops = append(ops, fieldsMap{"op": "text", "id": id, "replace": fieldsMap{"find": "Text", "with": "Word"}})
				case 8:
					next++
					ops = append(ops, fieldsMap{"op": "insert", "id": testID(next), "type": "question", "text": "Which?", "props": fieldsMap{"description": "Pick one.", "choices": []any{"A", "B"}}})
				}
			}
			edit := fieldsMap{"kind": "blocks", "action": "block.batch", "body": fieldsMap{"ops": ops}}
			who := attribution(start + uint64(p.revision))
			full := maps.Clone(edit)
			full["attribution"] = who
			want, wantErr := EditContent(today, "", nil, nil, nil, full, nil)
			_, err := p.change("w", PageChange{Number: p.revision, Base: p.revision, Ops: []PageOp{{Edit: edit}}}, who)
			if (err == nil) != (wantErr == nil) || err != nil && err.Error() != wantErr.Error() {
				t.Fatalf("run %d: %v, today %v\n%s", run, err, wantErr, asJSON(t, ops))
			}
			if err != nil {
				refused++
				continue
			}
			done++
			today = want
			all := maps.Clone(p.page.Blocks)
			maps.Copy(all, p.trash)
			if err := ValidateBlocks(all); err != nil {
				t.Fatalf("run %d: the page is not valid after %s", run, asJSON(t, ops))
			}
			if !reflect.DeepEqual(withoutPos(all), withoutPos(obj(want["blocks"]))) || !reflect.DeepEqual(p.page.Meta, want["meta"]) {
				t.Fatalf("run %d: %s\n gives %s %s\n today %s %s", run, asJSON(t, ops), asJSON(t, p.page.Meta), asJSON(t, all), asJSON(t, want["meta"]), asJSON(t, want["blocks"]))
			}
			if got, want := order(p.page.Blocks), order(visible(obj(want["blocks"]))); !slices.Equal(got, want) {
				t.Fatalf("run %d: %s\n orders %v\n today %v", run, asJSON(t, ops), got, want)
			}
			// Both go on from the same positions.
			maps.Copy(obj(today["blocks"]), all)
		}
	}
	if done < 1000 || refused < 1000 {
		t.Fatal("too few edits", done, refused)
	}
}

// A table counts its deleted rows, as it does today.
func TestATableHasALimitOfRowsWithItsDeletedOnes(t *testing.T) {
	blocks := fieldsMap{testID(1): fieldsMap{"type": "table", "parent": blockRoot, "pos": "V", "props": fieldsMap{"columns": []any{fieldsMap{"id": "c", "name": "C"}}}}}
	for n := range blockTableRows - 1 {
		row := fieldsMap{"type": blockRow, "parent": testID(1), "pos": fmt.Sprintf("a%dV", n), "props": fieldsMap{}, "cells": fieldsMap{}}
		if n%2 == 0 {
			row["deleted"] = number(1_900_000_000_000)
		}
		blocks[testID(10+n)] = row
	}
	r := ReplaceContent(PageState{}, nil, PageState{Meta: fieldsMap{"pageType": "blocks"}, Blocks: blocks})
	p := newSmallOwner(r.Page)
	p.trash, p.hidden = r.Off, r.Hidden
	who := fieldsMap{"writerId": testID(1), "timeMs": number(1_900_000_000_000)}
	for n, want := range []error{nil, errBlockLimit} {
		edit := fieldsMap{"kind": "blocks", "action": "block.batch", "body": fieldsMap{"ops": []any{fieldsMap{"op": "table", "id": testID(1), "action": "add-row", "row": testID(2000 + n)}}}}
		if _, err := p.change("w", PageChange{Number: 1, Base: p.revision, Ops: []PageOp{{Edit: edit}}}, who); !errors.Is(err, want) {
			t.Errorf("row %d: %v", n, err)
		}
	}
}

// A tab sends the marks of the blocks that a paste makes with them, 256
// operations at a time, in one change.
func TestAPasteBringsItsMarksInSeveralBatches(t *testing.T) {
	const blocks = 200
	var ops []any
	for n := range blocks {
		id := testID(100 + n)
		ops = append(ops, fieldsMap{"op": "insert", "id": id, "type": "paragraph", "text": "a bold word"})
		for at := range 3 {
			ops = append(ops, fieldsMap{"op": "text", "id": id, "format": fieldsMap{"from": number(uint64(at * 3)), "to": number(uint64(at*3 + 2)), "mark": "bold", "value": true}})
		}
	}
	var change []PageOp
	for batch := range slices.Chunk(ops, BlockBatchOps) {
		change = append(change, PageOp{Edit: fieldsMap{"kind": "blocks", "action": "block.batch", "body": fieldsMap{"ops": batch}}})
	}
	p := newSmallOwner(PageState{Meta: fieldsMap{"title": "Page", "pageType": "blocks"}, Blocks: fieldsMap{}})
	if _, err := p.change("w", PageChange{Number: 1, Base: p.revision, Ops: change}, fieldsMap{"writerId": testID(1), "timeMs": number(1)}); err != nil {
		t.Fatal(err)
	}
	for n := range blocks {
		if marks := obj(obj(p.page.Blocks[testID(100+n)])["text"])["marks"].([]any); len(marks) != 3 {
			t.Fatal(n, marks)
		}
	}
}

// The marks that a batch sets on a text are set at once. The page is the same as
// with a batch for each, and a wrong one is named by its number.
func TestMarksOfABatchAreTheSameAsOneByOne(t *testing.T) {
	r := rand.New(rand.NewSource(9118))
	who := fieldsMap{"writerId": testID(1), "timeMs": number(1)}
	edit := func(ops ...any) PageOp {
		return PageOp{Edit: fieldsMap{"kind": "blocks", "action": "block.batch", "body": fieldsMap{"ops": ops}}}
	}
	mark := func(id string, from, to int, name string, value any) any {
		return fieldsMap{"op": "text", "id": id, "format": fieldsMap{"from": number(uint64(from)), "to": number(uint64(to)), "mark": name, "value": value}}
	}
	start := func() *smallOwner {
		p := newSmallOwner(PageState{Meta: fieldsMap{"title": "Page", "pageType": "blocks"}, Blocks: fieldsMap{}})
		insert := func(n int) any {
			return fieldsMap{"op": "insert", "id": testID(n), "type": "paragraph", "text": "Ein Wört und 日本 mehr"}
		}
		if _, err := p.change("w", PageChange{Number: 1, Base: p.revision, Ops: []PageOp{edit(insert(2), insert(3))}}, who); err != nil {
			t.Fatal(err)
		}
		return p
	}
	for run := range 200 {
		var ops []any
		var single []PageOp
		for range 2 + r.Intn(30) {
			from := r.Intn(20)
			name, value := "bold", any(r.Intn(3) > 0)
			if r.Intn(3) == 0 {
				name, value = "link", []any{nil, "https://a.example", "https://b.example"}[r.Intn(3)]
			}
			op := mark(testID(2+r.Intn(5)/4), from, from+1+r.Intn(20-from), name, value)
			ops, single = append(ops, op), append(single, edit(op))
		}
		a, b := start(), start()
		one, err := a.change("w", PageChange{Number: 2, Base: a.revision, Ops: []PageOp{edit(ops...)}}, who)
		if err != nil {
			t.Fatal(run, err)
		}
		if _, err = b.change("w", PageChange{Number: 2, Base: b.revision, Ops: single}, who); err != nil {
			t.Fatal(run, err)
		}
		if asJSON(t, a.page) != asJSON(t, b.page) || len(one.Ops) > 2 {
			t.Fatalf("run %d:\n%s\n%s", run, asJSON(t, a.page), asJSON(t, b.page))
		}
	}
	p := start()
	good := mark(testID(2), 0, 3, "bold", true)
	_, err := p.change("w", PageChange{Number: 2, Base: p.revision, Ops: []PageOp{edit(good, good, mark(testID(2), 0, 99, "bold", true), good)}}, who)
	if refused := (*BlockRefused)(nil); !errors.As(err, &refused) || refused.Operation != 3 {
		t.Fatal(err)
	}
	// Several batches of one change have the limit of one together.
	many := make([]any, BlockBatchOps/2+1)
	for n := range many {
		many[n] = good
	}
	_, err = p.change("w", PageChange{Number: 2, Base: p.revision, Ops: []PageOp{edit(many...), edit(many...)}}, who)
	if refused := (*BlockRefused)(nil); !errors.As(err, &refused) || refused.Code != "COLAB_CAPACITY" {
		t.Fatal(err)
	}
}

// A large batch of edits is applied once per text (#9118): one change edits a
// full page. What rewrites far more is refused before anything of it is kept,
// and the batches of one change count together.
func TestALargeBatchOfEditsIsAppliedOncePerText(t *testing.T) {
	who := fieldsMap{"writerId": testID(1), "timeMs": number(1)}
	edit := func(ops []any) PageOp {
		return PageOp{Edit: fieldsMap{"kind": "blocks", "action": "block.batch", "body": fieldsMap{"ops": ops}}}
	}
	page := func(count int, text string) *smallOwner {
		p := newSmallOwner(PageState{Meta: fieldsMap{"title": "Page", "pageType": "blocks"}, Blocks: fieldsMap{}})
		var ops []any
		for n := range count {
			ops = append(ops, fieldsMap{"op": "insert", "id": testID(n), "type": "paragraph", "text": text})
		}
		if _, err := p.change("w", PageChange{Number: 1, Base: p.revision, Ops: []PageOp{edit(ops)}}, who); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// A full page: 130 words in each of its 62 texts of 63 KB.
	var text strings.Builder
	for n := range 130 {
		fmt.Fprintf(&text, "some_words of %d %s", 1000+n, strings.Repeat("and more ", 52))
	}
	p := page(62, text.String())
	var ops []any
	for n := range 130 * 62 {
		find := fmt.Sprintf("of %d ", 1000+n/62)
		ops = append(ops, fieldsMap{"op": "text", "id": testID(n % 62), "markdown": true, "autolink": true, "replace": fieldsMap{"find": find, "with": "**for** all "}})
	}
	if _, err := p.change("w", PageChange{Number: 2, Base: p.revision, Ops: []PageOp{edit(ops)}}, who); err != nil {
		t.Fatal("find and replace on a full page", err)
	}
	for id, block := range p.page.Blocks {
		got := obj(obj(block)["text"])
		if s := stringOf(got["s"]); strings.Count(s, "some_words for all and") != 130 || strings.Contains(s, "*") || len(got["marks"].([]any)) != 130 {
			t.Fatal(id, len(got["marks"].([]any)))
		}
	}
	// As many marks as a change takes, in turn on two of them.
	ops = nil
	for n := range BlockBatchOps {
		from := uint64(n * 7)
		ops = append(ops, fieldsMap{"op": "text", "id": testID(n % 2), "format": fieldsMap{"from": number(from), "to": number(from + 3), "mark": "italic", "value": true}})
	}
	if _, err := p.change("w", PageChange{Number: 3, Base: p.revision, Ops: []PageOp{edit(ops)}}, who); err != nil {
		t.Fatal("marks", err)
	}

	// Whole texts that have little in common with those before them.
	r := rand.New(rand.NewSource(1))
	letters := func() string {
		b := make([]byte, 1000)
		for n := range b {
			b[n] = "abcdefgh "[r.Intn(9)]
		}
		return string(b)
	}
	texts := []string{letters(), letters()}
	p = page(1, texts[0])
	rewrites := func(count int) (ops []any) {
		for n := range count {
			ops = append(ops, fieldsMap{"op": "text", "id": testID(0), "base": texts[n%2], "set": texts[1-n%2]})
		}
		return ops
	}
	if _, err := p.change("w", PageChange{Number: 2, Base: p.revision, Ops: []PageOp{edit(rewrites(256))}}, who); err != nil {
		t.Fatal("256 new texts", err)
	}
	before := asJSON(t, p.page)
	_, err := p.change("w", PageChange{Number: 3, Base: p.revision, Ops: []PageOp{edit(rewrites(500)), edit(rewrites(500))}}, who)
	if refused := (*BlockRefused)(nil); !errors.As(err, &refused) || refused.Code != "COLAB_CAPACITY" || asJSON(t, p.page) != before {
		t.Fatal(err)
	}
}

// The longest link converts and one byte more stays text; so does a style name
// that no style has.
func TestTheLongestLinkOfMarkdown(t *testing.T) {
	longest := "https://a.b/" + strings.Repeat("c", linkBytes-len("https://a.b/"))
	for text, want := range map[string]string{
		"[a](" + longest + ")":                   "a",
		"[a](" + longest + "c)":                  "[a](" + longest + "c)",
		"[a]{.highlight-orange .color-purple}":   "a",
		"[a]{." + strings.Repeat("x", 100) + "}": "[a]{." + strings.Repeat("x", 100) + "}",
	} {
		got, err := inlineWritten(fieldsMap{"markdown": true}, plain(text), [][2]int{{0, len(text)}})
		if err != nil || got["s"] != want {
			t.Errorf("%.40q: %.40q %v", text, got["s"], err)
		}
	}
}

func withoutPos(blocks fieldsMap) fieldsMap {
	out := fieldsMap{}
	for id, b := range blocks {
		c := maps.Clone(obj(b))
		delete(c, "pos")
		out[id] = c
	}
	return out
}

func visible(blocks fieldsMap) fieldsMap {
	out := fieldsMap{}
	for id, b := range blocks {
		if !BlockHidden(blocks, id) {
			out[id] = b
		}
	}
	return out
}

func order(blocks fieldsMap) []string {
	ids := slices.Collect(maps.Keys(blocks))
	key := func(id string) string {
		b := obj(blocks[id])
		return stringOf(b["parent"]) + "/" + stringOf(b["pos"]) + "/" + id
	}
	slices.SortFunc(ids, func(a, b string) int { return strings.Compare(key(a), key(b)) })
	return ids
}

// The file's expected parts are written by this test on request, from the
// inputs beside them, and reviewed like any other change of it.
func TestWriteExpectedPageChanges(t *testing.T) {
	if os.Getenv("TMT_BLESS_VECTORS") == "" {
		t.Skip("set TMT_BLESS_VECTORS=1 to write them again")
	}
	var corpus map[string][]map[string]any
	readVector(t, "page-change-v1.json", &corpus)
	into := func(v, to any) {
		d := json.NewDecoder(strings.NewReader(asJSON(t, v)))
		d.UseNumber()
		if err := d.Decode(to); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range corpus["over"] {
		var a, b Delta
		into(c["a"], &a)
		into(c["b"], &b)
		first := c["aFirst"].(bool)
		c["aOverB"], c["bOverA"] = a.Over(b, first), b.Over(a, !first)
		c["result"] = spliced(t, spliced(t, c["text"].(string), a), b.Over(a, !first))
	}
	for _, c := range corpus["pages"] {
		var page PageState
		into(c["page"], &page)
		p := newSmallOwner(page)
		for i, raw := range c["changes"].([]any) {
			row := raw.(map[string]any)
			var change PageChange
			into(row["change"], &change)
			applied, err := p.change(row["writer"].(string), change, obj(row["attribution"]))
			if row["refused"] != nil {
				continue
			}
			if err != nil {
				t.Fatalf("%s: change %d: %v", c["name"], i+1, err)
			}
			row["applied"] = applied.Shown()
		}
		trash := map[string]any{}
		for id, b := range p.trash {
			trash[id] = map[string]any{"root": p.hidden[id].Root, "until": p.hidden[id].Until, "block": b}
		}
		c["result"], c["trash"] = p.page, trash
	}
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(corpus); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vectors+"page-change-v1.json", out.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// As many blocks as a page holds go one after another between two others, in
// their order (#9122), with marks and a block elsewhere among them.
func TestARunOfInsertsFitsBetweenTwoBlocks(t *testing.T) {
	who := fieldsMap{"writerId": testID(1), "timeMs": number(1)}
	insert := func(n int, after any) fieldsMap {
		return fieldsMap{"op": "insert", "id": testID(n), "type": "paragraph", "text": "word", "after": after}
	}
	last := maxBlocks - 1
	page := newSmallOwner(PageState{Meta: fieldsMap{"title": "P", "pageType": "blocks"}, Blocks: fieldsMap{}})
	change := func(number uint64, ops ...any) {
		t.Helper()
		edit := fieldsMap{"kind": "blocks", "action": "block.batch", "body": fieldsMap{"ops": ops}}
		if _, err := page.change("w", PageChange{Number: number, Base: page.revision, Ops: []PageOp{{Edit: edit}}}, who); err != nil {
			t.Fatal(err)
		}
	}
	change(1, insert(0, nil), insert(last, testID(0)))
	var ops []any
	want := []string{testID(0)}
	for n := 1; n < last; n++ {
		ops = append(ops, insert(n, testID(n-1)))
		if n%7 == 0 {
			ops = append(ops, fieldsMap{"op": "text", "id": testID(n), "format": fieldsMap{"from": number(0), "to": number(4), "mark": "bold", "value": true}})
		}
		want = append(want, testID(n))
	}
	want = append(want, testID(last))
	// One that is taken out of the run starts another behind it.
	middle := len(ops) / 2
	ops = slices.Insert(ops, middle, any(fieldsMap{"op": "move", "id": testID(last), "after": nil}), any(fieldsMap{"op": "move", "id": testID(last), "after": testID(0)}))
	want = slices.Insert(want[:len(want)-1], 1, testID(last))
	change(2, ops...)
	longest := 0
	got := slices.SortedFunc(maps.Keys(page.page.Blocks), func(a, b string) int {
		return strings.Compare(stringOf(obj(page.page.Blocks[a])["pos"]), stringOf(obj(page.page.Blocks[b])["pos"]))
	})
	for _, id := range got {
		longest = max(longest, len(stringOf(obj(page.page.Blocks[id])["pos"])))
	}
	if !slices.Equal(got, want) {
		t.Fatal("the blocks are not in their order")
	}
	if longest > maxPosBytes/2 {
		t.Fatalf("a position of %d bytes", longest)
	}
}
