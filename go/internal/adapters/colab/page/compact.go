package page

import (
	"bytes"
	"context"
	"maps"
	"reflect"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// Compact merges only one writer's updates. Foreign content can depend on
// absent structs, so it uses merge-only and never content history rebuild.
func (o *Owner) Compact(ctx context.Context, v *View, w Writer, stream string) (int, error) {
	p := v.snapshot
	a := p.Authority
	st := p.Streams[stream]
	if st == nil || len(st.Updates) == 0 {
		return 0, nil
	}
	var signer *string
	if stream != w.ID {
		signer = &w.ID
	}
	var pair [2]colabstore.Envelope
	count := 0
	for i, ns := range []colabstore.Namespace{colabstore.Content, colabstore.Own} {
		cert, err := a.Writer(p.Devices[w.ID], w.ID, string(ns), a.Head.Revision, nil)
		if err != nil || p.Revoked[w.ID] || cert.SigningKey != colabmodel.SigningPublicKey(w.Seed) {
			return 0, ErrInvalid
		}
		covered, err := a.Writer(p.Devices[stream], stream, string(ns), a.Head.Revision, nil)
		if err != nil || signer != nil && (cert.IssuerKind != "member" || covered.IssuerKind != "member" || cert.IssuerID != a.Head.OwnerMember.ID || covered.IssuerID != cert.IssuerID) {
			return 0, ErrInvalid
		}
		parts := v.streams[stream][ns]
		merged := []byte{0, 0}
		// A namespace with no update holds only the empty checkpoint its
		// pair needs. Native has no object there, so nothing merges away.
		if _, ok := st.Checkpoints[ns]; !ok || len(parts) != 1 || !bytes.Equal(parts[0], merged) {
			count += len(parts)
		}
		if len(parts) > 0 {
			merged, err = o.Decoder.Merge(string(ns), parts, stopped(ctx))
			if err != nil {
				return 0, err
			}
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
				return 0, err
			}
			if !reflect.DeepEqual(expected, check.Projection) {
				return 0, ErrInvalid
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
			return 0, err
		}
		pair[i], err = entry(obj, stream)
		if err != nil {
			return 0, err
		}
	}
	return count, o.Store.CheckpointPair(ctx, o.Key, p, pair, signer)
}

// Combining a writer's own tail starts past these, as the native owner does.
const (
	combineUpdates = 50
	combineBytes   = 1 << 20
)

// CombineOwnTail merges this writer's own updates into a checkpoint once
// its tail passes the trigger. It reports whether it combined.
func (o *Owner) CombineOwnTail(ctx context.Context, v *View, w Writer) (bool, error) {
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
	if updates < combineUpdates && bytes < combineBytes {
		return false, nil
	}
	n, err := o.Compact(ctx, v, w, w.ID)
	return n > 0, err
}
