package page

import (
	"context"
	"reflect"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// ErrHistoryBlocked reports a page whose content history cannot be
// discarded locally: it is shared, archived, past its first epoch, or holds
// content another writer depends on.
var ErrHistoryBlocked = colabstore.ErrDenied

// DiscardHistory collects deleted content while retaining client clocks
// and installs it as this writer's checkpoint, discarding the edits and
// deleted text behind it. The current source, metadata, comments and
// threads are kept; the rebuilt projection must equal the current one.
func (o *Owner) DiscardHistory(ctx context.Context, v *View, w Writer, at uint64) error {
	p := v.snapshot
	a := p.Authority
	if !a.Policy.Writable() || p.Frozen || a.Policy.Public || a.Policy.Link || a.Policy.Epoch != 1 || len(v.batch.Baseline) > 0 {
		return ErrHistoryBlocked
	}
	for id, streams := range v.streams {
		if id != w.ID && len(streams[colabstore.Content]) > 0 {
			return ErrHistoryBlocked
		}
	}
	st := p.Streams[w.ID]
	if st == nil || st.Last == 0 || len(v.streams[w.ID][colabstore.Content]) == 0 {
		return ErrHistoryBlocked
	}
	rebuilt, own, err := o.rebuildHistory(ctx, v, w.ID)
	if err != nil {
		return err
	}
	c := writerContext(a, w, string(colabstore.Content))
	c.StreamSeq, c.PrevHash = number(st.Last+1), st.Hash
	// An empty update advances the signed stream with no document change.
	anchor, err := colabmodel.SealObject(c, p.Secret, w.Seed, []byte{0, 0})
	if err != nil {
		return err
	}
	c.Kind = "checkpoint"
	if c.PrevHash, err = anchor.Hash(); err != nil {
		return err
	}
	content, err := colabmodel.SealObject(c, p.Secret, w.Seed, rebuilt)
	if err != nil {
		return err
	}
	c.Namespace = string(colabstore.Own)
	owned, err := colabmodel.SealObject(c, p.Secret, w.Seed, own)
	if err != nil {
		return err
	}
	var envelopes [3]colabstore.Envelope
	for i, obj := range []*colabmodel.ObjectEnvelope{anchor, content, owned} {
		if envelopes[i], err = entry(obj, w.ID); err != nil {
			return err
		}
	}
	return o.Store.DiscardHistory(ctx, o.Key, p, envelopes[0], [2]colabstore.Envelope{envelopes[1], envelopes[2]}, at)
}

// StoredGzipBytes is the compressed size of everything the page stores.
func (v *View) StoredGzipBytes() (int, error) { return v.compressed(nil, 0) }

// A replacement must replay on its own and preserve every visible field.
func (o *Owner) rebuildHistory(ctx context.Context, v *View, id string) ([]byte, []byte, error) {
	result, err := o.Decoder.RebuildContent(v.streams[id][colabstore.Content], stopped(ctx))
	if err != nil {
		return nil, nil, err
	}
	if result.Projection != nil {
		return nil, nil, ErrHistoryBlocked
	}
	rebuilt := result.Merged
	check, err := o.Decoder.Decode(colabdecoder.Batch{Namespace: string(colabstore.Content), Updates: [][]byte{rebuilt}}, stopped(ctx))
	if err != nil {
		return nil, nil, err
	}
	if !reflect.DeepEqual(check.Projection, v.Content) {
		return nil, nil, ErrInvalid
	}
	own := []byte{0, 0}
	if parts := v.streams[id][colabstore.Own]; len(parts) > 0 {
		if own, err = o.Decoder.Merge(string(colabstore.Own), parts, stopped(ctx)); err != nil {
			return nil, nil, err
		}
	}
	return rebuilt, own, nil
}
