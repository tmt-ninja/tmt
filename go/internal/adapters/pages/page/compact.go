package page

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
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
	if len(v.DueTails(w)) > 0 {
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
	from    string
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
	if c.base == nil {
		return nil
	}
	var err error
	if c.collect {
		err = o.Store.CollectedPair(ctx, o.Key, c.base, c.pair)
	} else {
		err = o.Store.CheckpointPair(ctx, o.Key, c.base, c.pair, c.signer)
	}
	if err != nil || o.Pages == nil {
		return err
	}
	id := c.base.Authority.Page
	if to, err := o.Store.PageRevision(ctx, o.Key, id); err == nil {
		o.Pages.moved(id, c.from, to)
	}
	return nil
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
	return &Compaction{count, v.Revision, p, pair, signer, collect}, nil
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

// tail counts one stream's updates since its last checkpoint, and their bytes.
func (v *View) tail(stream string) (updates, bytes int) {
	for ns, parts := range v.streams[stream] {
		if _, ok := v.snapshot.Streams[stream].Checkpoints[ns]; ok && len(parts) > 0 {
			parts = parts[1:]
		}
		updates += len(parts)
		for _, part := range parts {
			bytes += len(part)
		}
	}
	return updates, bytes
}

// combinable lists the streams with updates that this writer may combine: its
// own first, then those of the owner's other devices.
func (v *View) combinable(w Writer) []string {
	var streams []string
	for _, id := range slices.Sorted(maps.Keys(v.streams)) {
		st := v.snapshot.Streams[id]
		if st == nil || len(st.Updates) == 0 || id != w.ID && (!v.ownerDevice(id) || v.snapshot.Revoked[id]) {
			continue
		}
		if id == w.ID {
			streams = slices.Insert(streams, 0, id)
		} else {
			streams = append(streams, id)
		}
	}
	return streams
}

// DueTails lists the streams to combine now: each that passes the trigger, or
// all of them once together they hold twice as much. The page's limit counts
// every device's updates, so many short tails fill it as one long one does.
func (v *View) DueTails(w Writer) []string {
	streams := v.combinable(w)
	var due []string
	all, allBytes := 0, 0
	for _, id := range streams {
		updates, bytes := v.tail(id)
		all, allBytes = all+updates, allBytes+bytes
		if updates >= combineUpdates || bytes >= combineBytes {
			due = append(due, id)
		}
	}
	if all >= 2*combineUpdates || allBytes >= 2*combineBytes {
		return streams
	}
	return due
}

// CombineTails combines each of the streams and returns the page as it is
// then. One that cannot be combined does not keep the others from it. each
// hears of a combined stream with the page after it, as space.db has it: a
// write-back may be what asks for room.
func (o *Owner) CombineTails(ctx context.Context, v *View, w Writer, streams []string, each func(stream string, merged int, after *View)) (*View, error) {
	var failed error
	for _, id := range streams {
		merged, err := o.Compact(ctx, v, w, id)
		if err != nil {
			failed = cmp.Or(failed, err)
			continue
		}
		if merged == 0 {
			continue
		}
		after, err := o.readStored(ctx, v.snapshot.Authority.Page)
		if err != nil {
			return v, err
		}
		v = after
		each(id, merged, v)
	}
	return v, failed
}

// Cut returns the checkpoints that cover a combined stream.
func (v *View) Cut(stream string) []colabstore.Envelope {
	st := v.snapshot.Streams[stream]
	if st == nil {
		return nil
	}
	var cut []colabstore.Envelope
	for _, ns := range []colabstore.Namespace{colabstore.Content, colabstore.Own} {
		if cp, ok := st.Checkpoints[ns]; ok {
			cut = append(cut, cp)
		}
	}
	return cut
}

// withRoom prepares a write, and once more on the combined page when the page
// holds too many changes for it. Combining keeps what the page says, so the
// caller's decision about v stands. A page that says something else by then is
// refused.
func (o *Owner) withRoom(ctx context.Context, v *View, w Writer, prepare func(*View) (*Publication, error)) (*Publication, error) {
	p, full := prepare(v)
	if !errors.Is(full, errTailFull) {
		return p, full
	}
	roomy, err := o.makeRoom(ctx, v, w)
	if err != nil {
		return nil, err
	}
	if roomy == nil {
		return nil, full
	}
	return prepare(roomy)
}

// makeRoom returns the combined page, or nil when nothing could be combined.
func (o *Owner) makeRoom(ctx context.Context, v *View, w Writer) (*View, error) {
	page := v.snapshot.Authority.Page
	next := v
	if o.Room != nil {
		if o.Room(ctx, page) != nil {
			return nil, nil
		}
		var err error
		if next, err = o.readStored(ctx, page); err != nil {
			return nil, err
		}
	} else {
		var err error
		next, err = o.CombineTails(ctx, v, w, v.combinable(w), func(stream string, _ int, after *View) {
			if o.Folded != nil {
				for _, cp := range after.Cut(stream) {
					o.Folded(cp)
				}
			}
		})
		// Without the others, what could be combined may be enough.
		if errors.Is(err, colabstore.ErrConflict) {
			return nil, err
		}
	}
	if next.Revision == v.Revision {
		return nil, nil
	}
	if !sameOwn(v.Own, next.Own) || !sameButPurged(v.Content, next.Content) {
		return nil, colabstore.ErrConflict
	}
	return next, nil
}

// sameOwn compares what each device wrote. Combining gives a device that wrote
// nothing of its own an empty record.
func sameOwn(before, after map[string]Object) bool {
	for id := range after {
		if before[id] == nil {
			for _, root := range after[id] {
				if len(object(root)) > 0 {
					return false
				}
			}
		} else if !reflect.DeepEqual(before[id], after[id]) {
			return false
		}
	}
	return len(before) <= len(after)
}

// sameButPurged compares a page before and after it was combined, which may
// also have removed blocks deleted long ago.
func sameButPurged(before, after Object) bool {
	left := object(after["blocks"])
	kept := maps.Clone(before)
	if blocks := object(before["blocks"]); len(blocks) > len(left) {
		blocks = maps.Clone(blocks)
		maps.DeleteFunc(blocks, func(id string, block any) bool {
			return left[id] == nil && object(block)["deleted"] != nil
		})
		kept["blocks"] = blocks
	}
	return reflect.DeepEqual(kept, after)
}
