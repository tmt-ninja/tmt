package page

import (
	"bytes"
	"context"
	"encoding/json"
	"maps"
	"reflect"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/colabschema"
)

// canCollect requires one owner writer for the entire content stream.
// Readers and writers of discussion alone introduce no content dependencies.
func (o *Owner) canCollect(ctx context.Context, v *View, w Writer) (bool, error) {
	if !v.ownerDevice(w.ID) || !v.onlyFrom(w) {
		return false, nil
	}
	kept, err := o.Store.HistoryKept(ctx, v.snapshot)
	return !kept, err
}

// PurgeDeleted prepares and commits a purge. It returns nil when nothing is
// due or the page cannot be collected.
func (o *Owner) PurgeDeleted(ctx context.Context, v *View, w Writer, op string, now uint64) (*Publication, error) {
	p, err := o.PreparePurge(ctx, v, w, op, now)
	if err != nil || p == nil {
		return nil, err
	}
	return p, o.CommitPurge(ctx, p)
}

// PreparePurge seals the removal of blocks deleted longer ago than the
// retention, as one ordinary signed update of this writer, and stores
// nothing. The compaction after it frees what the removed blocks held.
func (o *Owner) PreparePurge(ctx context.Context, v *View, w Writer, op string, now uint64) (*Publication, error) {
	blocks := object(v.Content["blocks"])
	if len(colabschema.PurgeBlocks(blocks, now, false)) == len(blocks) {
		return nil, nil
	}
	if ok, err := o.canCollect(ctx, v, w); err != nil || !ok {
		return nil, err
	}
	p, err := o.PrepareContent(ctx, v, w, op, colabdecoder.ContentEdit{Structured: Object{
		"kind": "purge", "action": "block.purge", "body": Object{},
		"attribution": Object{"writerId": w.ID, "timeMs": json.Number(number(now))},
	}})
	return p, err
}

// CommitPurge publishes a prepared purge. It refuses with ErrConflict when
// the page or who may read it changed since.
func (o *Owner) CommitPurge(ctx context.Context, p *Publication) error {
	data, _, err := o.Store.PublishPurge(ctx, o.Key, p.base, p.job, p.packet)
	if err != nil {
		return err
	}
	var out colabstore.Outcome
	if err := json.Unmarshal(data, &out); err != nil {
		return err
	}
	if out.Status != "committed" {
		return colabstore.ErrConflict
	}
	return nil
}

// CleanupDue reports whether compacting an idle page frees anything worth a
// write: its tail is due, a deleted block is past its retention, or its
// content stores far more than it shows. Otherwise again is when the next
// deleted block passes its retention, or 0.
func (o *Owner) CleanupDue(ctx context.Context, v *View, w Writer, now uint64) (due bool, again uint64) {
	if v.TailDue(w) {
		return true, 0
	}
	if ok, err := o.canCollect(ctx, v, w); err != nil || !ok {
		return false, 0
	}
	blocks := object(v.Content["blocks"])
	if len(colabschema.PurgeBlocks(blocks, now, false)) != len(blocks) {
		return true, 0
	}
	if st := v.snapshot.Streams[w.ID]; st != nil && len(st.Updates) > 0 {
		size := 0
		for _, part := range v.streams[w.ID][colabstore.Content] {
			size += len(part)
		}
		if shown, err := json.Marshal(v.Content); err == nil && size > combineBytes && size > 3*len(shown) {
			return true, 0
		}
	}
	return false, colabschema.NextPurge(blocks, now)
}

// Compaction is a writer's combined updates, sealed and not yet stored.
type Compaction struct {
	Merged  int // how many stored objects it replaces; 0 stores nothing
	base    *colabstore.PageSnapshot
	pair    [2]colabstore.Envelope
	signer  *string
	collect bool
}

// Compact prepares and commits one writer's compaction.
func (o *Owner) Compact(ctx context.Context, v *View, w Writer, stream string) (int, error) {
	c, err := o.PrepareCompact(ctx, v, w, stream)
	if err != nil {
		return 0, err
	}
	return c.Merged, o.CommitCompact(ctx, c)
}

// CommitCompact stores a prepared compaction. It refuses with ErrConflict
// when the page changed since, or who may read a collected one.
func (o *Owner) CommitCompact(ctx context.Context, c *Compaction) error {
	switch {
	case c.base == nil:
		return nil
	case c.collect:
		return o.Store.CollectedPair(ctx, o.Key, c.base, c.pair)
	}
	return o.Store.CheckpointPair(ctx, o.Key, c.base, c.pair, c.signer)
}

// PrepareCompact combines one writer's updates. For eligible content it
// also drops purged blocks and replaced text. Foreign content can depend
// on absent structs, so it only merges.
func (o *Owner) PrepareCompact(ctx context.Context, v *View, w Writer, stream string) (*Compaction, error) {
	var candidate []byte
	st := v.snapshot.Streams[stream]
	if st == nil || len(st.Updates) == 0 {
		return &Compaction{}, nil
	}
	if stream == w.ID && len(v.streams[stream][colabstore.Content]) > 0 {
		ok, err := o.canCollect(ctx, v, w)
		if err != nil {
			return nil, err
		}
		if ok {
			// The child rejects changes to the projection or client clocks.
			rebuilt, err := o.Decoder.RebuildContent(v.streams[stream][colabstore.Content], stopped(ctx))
			if err == nil && rebuilt.Projection == nil && len(rebuilt.Merged) <= colabmodel.MaxPlaintext {
				candidate = rebuilt.Merged
			}
		}
	}
	return o.preparePair(ctx, v, w, stream, candidate)
}

// preparePair checks even a successful rebuild against the admitted view.
// If it differs, retry with an ordinary merge of the original parts.
func (o *Owner) preparePair(ctx context.Context, v *View, w Writer, stream string, candidate []byte) (*Compaction, error) {
	p := v.snapshot
	a := p.Authority
	st := p.Streams[stream]
	var signer *string
	if stream != w.ID {
		signer = &w.ID
	}
	collect := false
	var pair [2]colabstore.Envelope
	count := 0
	for i, ns := range []colabstore.Namespace{colabstore.Content, colabstore.Own} {
		cert, err := a.Writer(p.Devices[w.ID], w.ID, string(ns), a.Head.Revision, nil)
		if err != nil || p.Revoked[w.ID] || cert.SigningKey != colabmodel.SigningPublicKey(w.Seed) {
			return nil, ErrInvalid
		}
		covered, err := a.Writer(p.Devices[stream], stream, string(ns), a.Head.Revision, nil)
		if err != nil || signer != nil && (cert.IssuerKind != "member" || covered.IssuerKind != "member" || cert.IssuerID != a.Head.OwnerMember.ID || covered.IssuerID != cert.IssuerID) {
			return nil, ErrInvalid
		}
		parts := v.streams[stream][ns]
		merged := []byte{0, 0}
		// A namespace with no update holds only the empty checkpoint its
		// pair needs. Native has no object there, so nothing merges away.
		if _, ok := st.Checkpoints[ns]; !ok || len(parts) != 1 || !bytes.Equal(parts[0], merged) {
			count += len(parts)
		}
		if len(parts) > 0 {
			if ns == colabstore.Content && candidate != nil && o.checkReplacement(ctx, v, stream, ns, candidate) == nil {
				merged, collect = candidate, true
			} else {
				merged, err = o.Decoder.Merge(string(ns), parts, stopped(ctx))
				if err != nil {
					return nil, err
				}
				if err := o.checkReplacement(ctx, v, stream, ns, merged); err != nil {
					return nil, err
				}
			}
		}
		c := writerContext(a, w, string(ns))
		c.StreamSeq = number(st.Last)
		c.PrevHash = st.Hash
		var obj *colabmodel.ObjectEnvelope
		if signer != nil {
			c.Kind = "fold"
			obj, err = colabmodel.SealFold(c, stream, p.Secret, w.Seed, merged)
		} else {
			c.Kind = "checkpoint"
			obj, err = colabmodel.SealObject(c, p.Secret, w.Seed, merged)
		}
		if err != nil {
			return nil, err
		}
		pair[i], err = entry(obj, stream)
		if err != nil {
			return nil, err
		}
	}
	return &Compaction{count, p, pair, signer, collect}, nil
}

func (o *Owner) checkReplacement(ctx context.Context, v *View, stream string, ns colabstore.Namespace, merged []byte) error {
	// A stream's content may depend on another writer. Check its
	// replacement against the entire page before installing either cut.
	batch := colabdecoder.Batch{Namespace: string(ns)}
	expected := v.Own[stream]
	if ns == colabstore.Content {
		batch.Baseline = v.batch.Baseline
		expected = v.Content
		for _, id := range slices.Sorted(maps.Keys(v.streams)) {
			if id == stream {
				batch.Updates = append(batch.Updates, merged)
			} else {
				batch.Updates = append(batch.Updates, v.streams[id][ns]...)
			}
		}
	} else {
		batch.Updates = [][]byte{merged}
	}
	check, err := o.Decoder.Decode(batch, stopped(ctx))
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(expected, check.Projection) {
		return ErrInvalid
	}
	return nil
}

// Combining a writer's own tail starts past these, as the native owner does.
const (
	combineUpdates = 50
	combineBytes   = 1 << 20
)

// TailDue reports whether this writer's updates since its last checkpoint
// pass the trigger.
func (v *View) TailDue(w Writer) bool {
	updates, bytes := 0, 0
	for ns, parts := range v.streams[w.ID] {
		if _, ok := v.snapshot.Streams[w.ID].Checkpoints[ns]; ok && len(parts) > 0 {
			parts = parts[1:]
		}
		updates += len(parts)
		for _, part := range parts {
			bytes += len(part)
		}
	}
	return updates >= combineUpdates || bytes >= combineBytes
}

// CombineOwnTail combines this writer's own updates into a checkpoint once
// its tail is due. It reports whether it combined.
func (o *Owner) CombineOwnTail(ctx context.Context, v *View, w Writer) (bool, error) {
	if !v.TailDue(w) {
		return false, nil
	}
	n, err := o.Compact(ctx, v, w, w.ID)
	return n > 0, err
}
