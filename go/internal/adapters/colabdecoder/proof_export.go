package colabdecoder

import (
	"errors"

	"github.com/reearth/ygo/crdt"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// ProofLive is one live Yjs document at the owner and one in a tab, for the
// throwaway page-owner proof (#8101). Not for main.
type ProofLive struct {
	owner, tab *crdt.Doc
	text       *crdt.YText
	update     []byte
}

// ProofLive copies the page edited last.
func (o *Owner) ProofLive(block string) (*ProofLive, error) {
	if len(o.open.held) == 0 {
		return nil, errors.New("no open page")
	}
	raw := crdt.EncodeStateAsUpdateV1(o.open.held[len(o.open.held)-1].reads, nil)
	l := &ProofLive{}
	for _, d := range []**crdt.Doc{&l.owner, &l.tab} {
		*d = crdt.New(crdt.WithGC(false))
		declare(*d, "content")
		if err := crdt.ApplyUpdateV1(*d, raw, nil); err != nil {
			return nil, err
		}
	}
	v, _ := l.tab.GetMap("blocks").Get(block)
	m, _ := v.(*crdt.YMap)
	if m == nil {
		return nil, errors.New("no such block")
	}
	v, _ = m.Get("text")
	if l.text, _ = v.(*crdt.YText); l.text == nil {
		return nil, errors.New("the block has no text")
	}
	l.tab.OnUpdate(func(update []byte, _ any) { l.update = update })
	return l, nil
}

// Type makes one letter in the tab.
func (l *ProofLive) Type() {
	l.tab.Transact(func(tx *crdt.Transaction) { l.text.Insert(tx, 1, "x", crdt.Attributes{}) })
}

// Arrive is what the owner does with it before it can be stored.
func (l *ProofLive) Arrive() (int, error) {
	if err := crdt.ApplyUpdateV1(l.owner, l.update, nil); err != nil {
		return 0, err
	}
	view, err := project(l.owner, "content")
	if err != nil {
		return 0, err
	}
	return len(l.update), colabschema.ValidateContent(view)
}
