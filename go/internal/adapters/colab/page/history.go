package page

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/colabdecoder"
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// ErrHistoryBlocked reports a page whose content history cannot be
// discarded locally: it is pinned, archived, past its first epoch, or holds
// content another writer depends on.
var ErrHistoryBlocked = colabstore.ErrDenied

// ErrNoHistory reports a page that already stores nothing behind its current
// content, so a discard would free nothing.
var ErrNoHistory = errors.New("COLAB_NO_HISTORY")

// DiscardHistory collects deleted content while retaining client clocks
// and installs it as this writer's checkpoint, discarding the edits and
// deleted text behind it. The current source, metadata, comments and
// threads are kept; the rebuilt projection must equal the current one.
func (o *Owner) DiscardHistory(ctx context.Context, v *View, w Writer, at uint64) error {
	p := v.snapshot
	a := p.Authority
	if ok, err := o.canCollect(ctx, v, w); err != nil {
		return err
	} else if !ok {
		return ErrHistoryBlocked
	}
	st := p.Streams[w.ID]
	if st == nil || st.Last == 0 || len(v.streams[w.ID][colabstore.Content]) == 0 {
		return ErrHistoryBlocked
	}
	rebuilt, own, err := o.rebuildHistory(ctx, v, w.ID)
	if err != nil {
		return err
	}
	stored := 0
	for _, part := range v.streams[w.ID][colabstore.Content] {
		stored += len(part)
	}
	if len(rebuilt) >= stored {
		return ErrNoHistory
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

type HistoryPreview struct {
	Before     int                        `json:"beforeGzipBytes"`
	After      *int                       `json:"afterGzipBytes"`
	Headroom   *int                       `json:"headroomBytes"`
	Rewrites   *int                       `json:"estimatedWholeRewrites"`
	Fits       *bool                      `json:"writeFits"`
	Detail     string                     `json:"writeDetail"`
	Blocked    *string                    `json:"blocked"`
	Loss       string                     `json:"historyLoss"`
	Changes    *bool                      `json:"changesHistoryPolicy"`
	Recipients *int                       `json:"affectedRecipients"`
	Discard    *colabstore.HistoryDiscard `json:"discard"`
}

func (v *View) historyBlock(local, pinned string, seq uint64) (string, error) {
	a := v.snapshot.Authority
	p := a.Policy
	if v.snapshot.Frozen {
		return "", colabstore.ErrConflict
	}
	if !p.Writable() {
		return "Page is archived or deleted.", nil
	}
	switch {
	case p.Epoch != 1 || len(v.batch.Baseline) > 0:
		return fmt.Sprintf("Epoch %d depends on an earlier baseline.", p.Epoch), nil
	case object(v.Content["meta"])["pageType"] != nil:
		return "This preview supports HTML pages only.", nil
	case pinned != "":
		return fmt.Sprintf("Content checkpoint %s at sequence %d is pinned.", pinned, seq), nil
	}
	for _, id := range slices.Sorted(maps.Keys(v.content)) {
		if id != local {
			return fmt.Sprintf("Content from writer %s must be preserved.", id), nil
		}
	}
	if !v.ownerDevice(local) || len(v.streams[local][colabstore.Content]) == 0 {
		return "No local content writer to rebuild.", nil
	}
	return "", nil
}

// PreviewHistory measures the same paired replacement as DiscardHistory, and
// what the page stores now, at one moment of the space. Candidate edits only
// exercise the decoder and admission checks.
func (o *Owner) PreviewHistory(ctx context.Context, id string, source *string) (*colabstore.Usage, *HistoryPreview, error) {
	local, err := o.Key.LocalWriterID()
	if err != nil {
		return nil, nil, err
	}
	var usage *colabstore.Usage
	var p *colabstore.PageSnapshot
	var pinned string
	var seq uint64
	var discard *colabstore.HistoryDiscard
	err = o.Store.Together(ctx, o.Key, func(r *colabstore.Reading) error {
		var err error
		if usage, p, err = r.Usage(ctx, id); err != nil {
			return err
		}
		if pinned, seq, err = r.PinnedContent(ctx, id); err != nil {
			return err
		}
		if st := p.Streams[local]; st != nil {
			discard, err = r.HistoryDiscardSize(ctx, colabstore.Stream{Page: id, Epoch: p.Authority.Policy.Epoch, ID: local}, st.Last)
		}
		return err
	})
	if err != nil {
		return nil, nil, err
	}
	v, err := o.foldStored(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	reason, err := v.historyBlock(local, pinned, seq)
	if err != nil {
		return nil, nil, err
	}
	preview, err := o.previewHistory(ctx, v, local, reason, discard, source)
	return usage, preview, err
}

func (o *Owner) previewHistory(ctx context.Context, v *View, local, reason string, discard *colabstore.HistoryDiscard, source *string) (*HistoryPreview, error) {
	before, err := v.StoredGzipBytes()
	if err != nil {
		return nil, err
	}
	r := &HistoryPreview{Before: before, Detail: "Fit unknown. Supply the proposed HTML with --source FILE (or --source - for stdin).", Loss: "Discarded content edits and deleted text in the rebuilt writer checkpoint would no longer be recoverable. Current source, metadata, comments and threads must be preserved."}
	if reason != "" {
		r.Blocked = &reason
		return r, nil
	}
	content, own, err := o.rebuildHistory(ctx, v, local)
	if errors.Is(err, ErrHistoryBlocked) {
		reason = "This writer's updates depend on content outside its own stream."
		r.Blocked = &reason
		return r, nil
	}
	if err != nil {
		return nil, err
	}
	if len(content) > colabmodel.MaxPlaintext {
		reason = "The rebuilt writer exceeds the single checkpoint limit."
		r.Blocked = &reason
		return r, nil
	}
	// Replace the local stream only. Other writers' discussion tails still
	// count against both the compressed and recent-update limits.
	candidate := *v
	candidate.batch.Updates = [][]byte{content}
	candidate.streams = maps.Clone(v.streams)
	candidate.streams[local] = map[colabstore.Namespace][][]byte{colabstore.Content: {content}, colabstore.Own: {own}}
	snap := *v.snapshot
	snap.Streams = maps.Clone(snap.Streams)
	snap.Streams[local] = &colabstore.PageStream{Checkpoints: map[colabstore.Namespace]colabstore.Envelope{colabstore.Content: {}, colabstore.Own: {}}}
	candidate.snapshot = &snap
	after, err := candidate.StoredGzipBytes()
	if err != nil {
		return nil, err
	}
	if after > gzipLimit {
		reason = "The rebuilt page still exceeds the compressed page limit."
		r.Blocked = &reason
		return r, nil
	}
	room := gzipLimit - after
	r.After, r.Headroom = &after, &room
	if html := str(v.Content["html"]); html != "" {
		n, err := gzipSize([][]byte{[]byte(html)}, 0)
		if err != nil {
			return nil, err
		}
		estimate := room / n
		r.Rewrites = &estimate
	}
	if source != nil {
		updates, _, err := o.Decoder.PrepareContent(candidate.batch, v.Content, colabdecoder.ContentEdit{Source: *source}, stopped(ctx))
		if err == nil {
			err = candidate.admit(updates)
		}
		fits := err == nil
		if fits || errors.Is(err, colabstore.ErrCapacity) {
			r.Fits = &fits
		}
		r.Detail = "The supplied source fits the candidate."
		if err != nil {
			r.Detail = fmt.Sprintf("The supplied write could not be prepared: %v", err)
		}
	}
	// A checkpoint changes neither the history mode nor any grants.
	r.Changes, r.Recipients = new(bool), new(int)
	r.Discard = discard
	return r, nil
}
