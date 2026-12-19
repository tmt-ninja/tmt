package colabdecoder

import (
	"reflect"
	"slices"
	"sync"

	"github.com/reearth/ygo/crdt"
)

// A document costs several times its input in memory. These bounds keep the
// pages being edited.
const (
	openPagesKept = 8
	openBytesKept = 8 << 20
)

// openPages keeps decoded content between edits, the last used at the end. It
// is only a copy: a page is found by the exact bytes it was made from, so
// whatever else those bytes become, by a cleanup, a new epoch or an edit that
// was not committed, is another page and is decoded from what is stored.
type openPages struct {
	mu   sync.Mutex
	held []*openPage
}

type openPage struct {
	input [32]byte
	size  int
	view  object
	edits *crdt.Doc // where edits are made
	reads *crdt.Doc // where their updates are replayed, as any reader does
}

// take removes the page from the list, so one edit at a time has it.
func (p *openPages) take(input [32]byte) *openPage {
	p.mu.Lock()
	defer p.mu.Unlock()
	i := slices.IndexFunc(p.held, func(o *openPage) bool { return o.input == input })
	if i < 0 {
		return nil
	}
	page := p.held[i]
	p.held = slices.Delete(p.held, i, i+1)
	return page
}

func (p *openPages) keep(page *openPage) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.held = append(p.held, page)
	total := 0
	for i := len(p.held) - 1; i >= 0; i-- {
		total += p.held[i].size
		if len(p.held)-i > openPagesKept || total > openBytesKept {
			p.held = slices.Delete(p.held, 0, i+1)
			return
		}
	}
}

// edit changes the page's content from before to next and returns the updates,
// or nil when a child should do it: for content this process cannot decode,
// or that does not show before.
func (p *openPages) edit(batch Batch, before, next object) (updates [][]byte) {
	defer func() {
		if recover() != nil {
			updates = nil
		}
	}()
	if batch.size() > openBytesKept {
		return nil
	}
	inputs := batch.inputs()
	page := p.take(batch.digest())
	if page == nil {
		doc, view, err := contentDoc(inputs)
		if err != nil {
			return nil
		}
		page = &openPage{view: view, edits: doc}
	}
	if !reflect.DeepEqual(page.view, before) {
		return nil
	}
	updates, err := contentUpdates(page.edits, false, before, next, updateBytes-1024)
	if err != nil {
		return nil
	}
	if page.reads == nil {
		page.reads, page.view, err = contentDoc(append(inputs, updates...))
	} else {
		for _, update := range updates {
			if err = crdt.ApplyUpdateV1(page.reads, update, nil); err != nil {
				return nil
			}
		}
		page.view, err = project(page.reads, "content")
	}
	if err != nil || !reflect.DeepEqual(page.view, next) {
		return nil
	}
	after := batch.with(updates)
	page.input, page.size = after.digest(), after.size()
	p.keep(page)
	return updates
}

func (b Batch) inputs() [][]byte {
	if len(b.Baseline) == 0 {
		return slices.Clone(b.Updates)
	}
	return append([][]byte{b.Baseline}, b.Updates...)
}

// with is the batch after these updates.
func (b Batch) with(updates [][]byte) Batch {
	b.Updates = append(slices.Clip(b.Updates), updates...)
	return b
}
