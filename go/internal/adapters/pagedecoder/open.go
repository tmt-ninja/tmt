package colabdecoder

import (
	"log"
	"reflect"
	"slices"
	"sync"
	"time"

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
	slow map[string]bool // pages left to a child until a restart
}

type openPage struct {
	page  string
	input [32]byte
	size  int
	used  time.Time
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

// keep makes this the only input of its page that is open. A combining makes
// other bytes of a page, and its former ones do not come back (#9551).
func (p *openPages) keep(page *openPage) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.held = slices.DeleteFunc(p.held, func(o *openPage) bool { return o.page == page.page })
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

// edit changes a page this owner wrote from before to next, a checked view,
// and returns the updates. It returns nil when a child should do it: when this
// process cannot decode the page or does not see before, or when an earlier
// edit of it took longer than a child may.
func (p *openPages) edit(batch Batch, before, next object, budget time.Duration, stop func() bool) (updates [][]byte) {
	if batch.size() > openBytesKept || len(batch.Updates) > MaxUpdates || p.isSlow(batch.OwnPage) {
		return nil
	}
	started := time.Now()
	defer func() {
		if cause := recover(); cause != nil {
			log.Printf("colab: page %s is edited in a child after a panic: %v", batch.OwnPage, cause)
			updates = nil
		}
		// Nothing can stop a decode in this process, so one that overran is the last.
		if took := time.Since(started); took > budget {
			p.setSlow(batch.OwnPage)
			log.Printf("colab: page %s is edited in a child from now on: one edit here took %v", batch.OwnPage, took)
		}
	}()
	inputs := batch.inputs()
	page := p.take(batch.digest())
	if page == nil {
		doc, view, err := contentDoc(inputs)
		if err != nil {
			return nil
		}
		page = &openPage{view: view, edits: doc}
	}
	if !reflect.DeepEqual(page.view, before) || stop != nil && stop() {
		return nil
	}
	updates, err := contentUpdates(page.edits, false, batch.writeBack, before, next, updateBytes-1024)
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
	page.page, page.input, page.size, page.used = batch.OwnPage, after.digest(), after.size(), time.Now()
	p.keep(page)
	return updates
}

func (p *openPages) isSlow(page string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.slow[page]
}

func (p *openPages) setSlow(page string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.slow == nil {
		p.slow = map[string]bool{}
	}
	p.slow[page] = true
}

// CloseIdle forgets the open pages nobody has edited since then.
func (o *Owner) CloseIdle(since time.Time) {
	p := &o.open
	p.mu.Lock()
	defer p.mu.Unlock()
	p.held = slices.DeleteFunc(p.held, func(page *openPage) bool { return page.used.Before(since) })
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
