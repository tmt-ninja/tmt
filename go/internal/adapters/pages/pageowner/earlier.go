package pageowner

import (
	"cmp"
	"context"
	"slices"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/adapters/pages/pagerecord"
)

// earlierBytes bounds the earlier texts in one answer.
var earlierBytes = 2 << 20 // tests take less

// EarlierText is a text that a block had until At, when Who changed it.
type EarlierText struct {
	Revision uint64         `json:"revision"`
	At       uint64         `json:"at"`
	Who      pagerecord.Who `json:"who,omitzero"`
	Text     any            `json:"text"`
}

// Removed is a deleted block that can come back with all that is under it.
type Removed struct {
	ID    string         `json:"id"`
	At    uint64         `json:"at"`
	Who   pagerecord.Who `json:"who,omitzero"`
	Block object         `json:"block"`
	Under int            `json:"under"` // how many blocks are under it
}

// reads reports whether a connection may see what left the page: only a device
// that may change it, as long as it may. The caller holds the page.
func (p *Page) reads(s *Sub) error {
	if !p.subs[s] {
		return ErrClosed
	}
	if s.Writer == "" || !p.page.Devices[s.Device] {
		return ErrDenied
	}
	return nil
}

// EarlierTexts lists the texts that a block had, the newest first. A version
// that differs from the one after it only in something else is not a text of
// its own.
func (p *Page) EarlierTexts(ctx context.Context, s *Sub, id string, now uint64) ([]EarlierText, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.reads(s); err != nil {
		return nil, err
	}
	shown, _ := p.now.Blocks[id].(object)
	list, err := p.store.Versions(ctx, p.page, id, now)
	if err != nil || shown == nil {
		return nil, err
	}
	out, size := []EarlierText{}, 0
	after := letters(shown)
	for _, v := range list {
		var block object
		if err = decode(v.Value, &block); err != nil {
			return nil, err
		}
		text := letters(block)
		if text == after {
			continue
		}
		after = text
		if size += len(v.Value); size > earlierBytes && len(out) > 0 {
			break
		}
		out = append(out, EarlierText{v.Revision, v.At, named(v.Who), block["text"]})
	}
	return out, nil
}

func letters(block object) string {
	text, _ := block["text"].(object)
	s, _ := text["s"].(string)
	return s
}

// RemovedBlocks lists the deleted blocks that can come back now, the newest
// first. One under another deleted block comes back with that, or after it.
func (p *Page) RemovedBlocks(ctx context.Context, s *Sub, now uint64) ([]Removed, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.reads(s); err != nil {
		return nil, err
	}
	rows, err := p.store.Trash(ctx, p.page, now)
	if err != nil {
		return nil, err
	}
	blocks, err := trashed(rows)
	if err != nil {
		return nil, err
	}
	under := map[string]int{}
	for id, row := range rows {
		if id != row.Root {
			under[row.Root]++
		}
	}
	out := []Removed{}
	for id, row := range rows {
		block := blocks[id].(object)
		parent, _ := block["parent"].(string)
		if row.Root != id || rows[parent] != nil {
			continue
		}
		// What an archived topic held comes back with the topic, from its own page.
		topic, _ := p.now.Blocks[parent].(object)
		if props, _ := topic["props"].(object); props["archived"] != nil {
			continue
		}
		at, err := strconv.ParseUint(number(block["deleted"]), 10, 63)
		if err != nil {
			return nil, err
		}
		out = append(out, Removed{id, at, named(row.Who), block, under[id]})
	}
	slices.SortFunc(out, func(a, b Removed) int { return cmp.Or(cmp.Compare(b.At, a.At), cmp.Compare(a.ID, b.ID)) })
	return out, nil
}

// named is who it was as a reader sees it: nobody without a name.
func named(w pagerecord.Who) pagerecord.Who {
	if w.Name == "" {
		return pagerecord.Who{}
	}
	return pagerecord.Who{Name: w.Name, Agent: w.Agent}
}
