package serve

import (
	"cmp"
	"context"
	"slices"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/spacestore"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

type streamKey struct {
	id string
	ns spacestore.Namespace
}
type part struct {
	e          spacestore.Envelope
	checkpoint bool
}

func (p *peer) catchup(ctx context.Context, f frame, epoch uint64) error {
	s := p.server
	// After hello the browser confirms live delivery with no cursors.
	// Only a nonempty subscribe asks us to replay another snapshot.
	if f.Type == "subscribe" && len(f.Cursors) == 0 {
		if p.scope != f.scope {
			return spacestore.ErrDenied
		}
		p.subscribed = true
		return p.offerPage(f.scope)
	}
	positions, err := p.cursors(ctx, f, epoch)
	if err != nil {
		return err
	}
	if f.Type == "ack" {
		return p.acknowledge()
	}
	p.catching = true
	defer func() {
		p.catching, p.late = false, late{}
		for len(p.acks) > 0 {
			<-p.acks
		}
	}()
	w := &p.output
	w.Lock()
	if w.active && (len(w.pending) != 0 || p.scope != f.scope) {
		w.Unlock()
		return spacestore.ErrResync
	}
	credit := frameWindow - w.outstanding
	w.active = false
	w.Unlock()
	p.subscribed = false
	p.scope = f.scope
	// The client admits at most eight outstanding frames, including
	// chunks. Keep the snapshot local and release the hub while waiting
	// for credit so a stalled tab cannot block writers or other peers.
	send := func(sc scope, kind string, fields object) error {
		if credit == 0 {
			if err := p.awaitCatchupAck(ctx, sc, epoch); err != nil {
				return err
			}
			credit++
		}
		credit--
		return p.send(sc, kind, fields)
	}
	var after uint64
	if f.Type == "hello" {
		n, ok := pagemodel.Decimal(f.Membership, true)
		if !ok {
			return spacestore.ErrInvalid
		}
		after = n
	}
	var boot *spacestore.Bootstrap
	if p.reader != "" {
		var session *readerSession
		if session, err = s.checkReader(ctx, p.reader, f.scope); err == nil {
			boot, err = s.owner.Store.BootstrapReader(ctx, s.owner.Key, f.Page, session.chain, readerNow(), epoch, after)
		}
	} else {
		boot, err = s.owner.Store.BootstrapOwner(ctx, s.owner.Key, p.device, f.Page, epoch, after)
	}
	if err != nil {
		return err
	}
	if err = s.sendCatchup(ctx, f.scope, boot, positions, after, false, send); err != nil {
		return err
	}
	// Acks that arrived while the last frames were leaving.
	for len(p.acks) > 0 {
		if _, err = p.cursors(ctx, <-p.acks, epoch); err != nil {
			return err
		}
		if credit++; credit > frameWindow {
			return spacestore.ErrInvalid
		}
	}
	w.Lock()
	w.active = true
	w.outstanding = frameWindow - credit
	w.Unlock()
	p.subscribed = true
	for _, tell := range p.late.tell {
		tell(ctx, p)
	}
	return nil
}

func (s *Server) sendCatchup(ctx context.Context, sc scope, boot *spacestore.Bootstrap, positions map[streamKey]spacestore.Cursor, after uint64, retained bool, send sendFrame) error {
	var err error
	snap := boot.Snapshot
	head := snap.Authority.Head
	root := s.owner.Key.OwnerPublic()
	membership := object{"revision": number(head.Revision), "statementHash": encode(head.Hash[:]), "ownerKey": encode(root[:])}
	first := object{"membershipHead": membership, "baseline": nil, "streams": []any{}, "more": true}
	if len(snap.Descriptor) > 0 {
		first["baseline"] = encode(snap.Descriptor)
	}
	remaining := boot.Statements
	// A fresh peer needs a verified head on the first frame, even after an
	// epoch advance. Budget the statements once deliver has chosen between
	// inline baseline bytes and a chunk reference.
	sendFirst := func(sc scope, kind string, fields object) error {
		if kind == "catchup" {
			membership["statements"], membership["more"] = []string{}, true
			frame, err := encodeFrame(sc, kind, fields)
			if err != nil {
				return err
			}
			budget := min(60<<10, frameLimit-len(frame)-64)
			membership["statements"], remaining = prefix(remaining, budget, 64)
			if after == 0 && len(remaining) == len(boot.Statements) {
				return spacestore.ErrCapacity
			}
			membership["more"] = len(remaining) > 0
		}
		return send(sc, kind, fields)
	}
	if len(snap.Baseline) > 0 {
		obj, err := pagemodel.ParseObjectBytes(snap.Baseline)
		if err != nil {
			return err
		}
		hash, err := obj.Hash()
		if err != nil {
			return err
		}
		entry := object{"envelopeHash": encode(hash[:])}
		first["baselineObject"] = entry
		err = deliver(sendFirst, sc, "catchup", first, entry, "envelope", snap.Baseline, hash)
		if err != nil {
			return err
		}
	} else if err = sendFirst(sc, "catchup", first); err != nil {
		return err
	}
	for len(remaining) > 0 {
		entries, rest := prefix(remaining, 60<<10, 64)
		if len(entries) == 0 {
			return spacestore.ErrCapacity
		}
		if err = send(sc, "catchup", object{"membership": object{"statements": entries, "more": len(rest) > 0}, "streams": []any{}, "more": true}); err != nil {
			return err
		}
		remaining = rest
	}

	var parts []part
	hasStreams := false
	for id, st := range snap.Streams {
		for ns, cp := range st.Checkpoints {
			hasStreams = true
			if positions[streamKey{id, ns}].Sequence == 0 {
				if retained {
					parts = append(parts, part{cp, true})
					continue
				}
				next, err := s.owner.Store.NamespaceNext(ctx, cp.Stream, ns, spacestore.Cursor{})
				if err != nil {
					return err
				}
				if next != nil && next.Checkpoint {
					if cp.Hash != next.Hash {
						return spacestore.ErrResync
					}
					parts = append(parts, part{cp, true})
				}
			}
		}
		for _, e := range st.Updates {
			hasStreams = true
			if e.Sequence > positions[streamKey{id, e.Namespace}].Sequence {
				parts = append(parts, part{e, false})
			}
		}
	}
	for wraps := boot.Wraps; ; {
		entries, rest := prefix(wraps, 60<<10, 512)
		if len(wraps) > 0 && len(entries) == 0 {
			return spacestore.ErrCapacity
		}
		if err = send(sc, "catchup", object{"wraps": entries, "streams": []any{}, "more": hasStreams || len(rest) > 0}); err != nil {
			return err
		}
		if len(rest) == 0 {
			break
		}
		wraps = rest
	}
	slices.SortFunc(parts, func(x, y part) int {
		if x.checkpoint != y.checkpoint {
			if x.checkpoint {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(x.e.Stream.ID, y.e.Stream.ID), cmp.Compare(x.e.Sequence, y.e.Sequence), cmp.Compare(x.e.Namespace, y.e.Namespace))
	})
	seen := map[string]bool{}
	anchored := map[string]bool{}
	for _, part := range parts {
		if err = ctx.Err(); err != nil {
			return err
		}
		e := part.e
		obj, err := pagemodel.ParseObjectBytes(e.Bytes)
		if err != nil {
			return err
		}
		h, err := obj.Header()
		if err != nil {
			return err
		}
		hash, err := obj.Hash()
		if err != nil || hash != e.Hash || h.Context.Page != sc.Page || h.Context.Space != sc.Space || h.Context.Epoch != sc.Epoch || h.Context.Namespace != string(e.Namespace) || h.Context.StreamSeq != number(e.Sequence) {
			return spacestore.ErrInvalid
		}
		chains := []object{}
		for _, id := range []string{e.Stream.ID, h.Context.AuthorDevice} {
			if seen[id] {
				continue
			}
			chain := snap.Devices[id]
			if chain == nil {
				return spacestore.ErrDenied
			}
			raw, err := chain.JSON()
			if err != nil {
				return err
			}
			chains = append(chains, chainEntry(id, raw, snap.Guests[id]))
			seen[id] = true
		}
		if h.CoveredDevice != nil {
			key := e.Stream.ID + ":" + number(e.Sequence)
			if !anchored[key] {
				anchor, ok := snap.Streams[e.Stream.ID].Anchors[e.Sequence]
				if !ok {
					return spacestore.ErrResync
				}
				if err = sendStream(sc, send, anchor, "anchor", chains); err != nil {
					return err
				}
				anchored[key] = true
				chains = []object{}
			}
		}
		kind := "tail"
		if part.checkpoint {
			kind = "checkpoint"
		}
		if err = sendStream(sc, send, e, kind, chains); err != nil {
			return err
		}
	}
	if hasStreams {
		if err = send(sc, "catchup", object{"streams": []any{}, "more": false}); err != nil {
			return err
		}
	}
	return nil
}

func prefix(list []string, budget, max int) ([]string, []string) {
	entries := []string{}
	for len(list) > 0 && len(entries) < max && budget >= len(list[0])+4 {
		entries = append(entries, list[0])
		budget -= len(list[0]) + 4
		list = list[1:]
	}
	return entries, list
}

func sendStream(sc scope, send sendFrame, e spacestore.Envelope, kind string, chains []object) error {
	entry := object{"seq": number(e.Sequence), "envelopeHash": encode(e.Hash[:])}
	stream := object{"streamId": e.Stream.ID, "namespace": e.Namespace, "checkpoint": nil, "tail": []object{}}
	if kind == "tail" {
		stream[kind] = []object{entry}
	} else {
		stream[kind] = entry
	}
	data := object{"chains": chains, "streams": []object{stream}, "more": true}
	return deliver(send, sc, "catchup", data, entry, "envelope", e.Bytes, e.Hash)
}

// catchupAck hands an ack to the running catchup. The read loop admits every
// other ack itself.
func (p *peer) catchupAck(f frame) bool {
	p.server.hub.Lock()
	defer p.server.hub.Unlock()
	if !p.catching {
		return false
	}
	select {
	case p.acks <- f:
	default: // More acks than frames.
		p.end()
	}
	return true
}

// Only a matching ACK can advance this snapshot. Writes go on during the
// unlocked wait, and toPage keeps them for the peer.
func (p *peer) awaitCatchupAck(ctx context.Context, sc scope, epoch uint64) error {
	s := p.server
	s.hub.Unlock()
	var ack frame
	var err error
	select {
	case ack = <-p.acks:
	case <-ctx.Done():
		// No credit returned, even for an error frame.
		p.end()
		err = ctx.Err()
	case <-p.gone:
		err = spacestore.ErrInvalid
	}
	s.hub.Lock()
	if err != nil {
		return err
	}
	if ack.scope != sc {
		return spacestore.ErrInvalid
	}
	if err := p.admit(ctx, sc); err != nil {
		return err
	}
	if p.tooLate() {
		return spacestore.ErrResync
	}
	_, err = p.cursors(ctx, ack, epoch)
	return err
}

func (p *peer) cursors(ctx context.Context, f frame, epoch uint64) (map[streamKey]spacestore.Cursor, error) {
	s := p.server
	if f.Type == "ack" && p.scope != f.scope {
		return nil, spacestore.ErrDenied
	}
	if len(f.Cursors) > 256 {
		return nil, spacestore.ErrCapacity
	}
	positions := map[streamKey]spacestore.Cursor{}
	for _, c := range f.Cursors {
		key := streamKey{c.Stream, c.Namespace}
		_, dup := positions[key]
		n, ok := pagemodel.Decimal(c.Seq, true)
		hash, valid := pagemodel.Binary(c.Hash, 32)
		if dup || !ok || !valid || len(hash) != 32 || !pagemodel.ValidGeneratedID(c.Stream) {
			return nil, spacestore.ErrInvalid
		}
		cursor := spacestore.Cursor{Sequence: n, Hash: [32]byte(hash)}
		if err := s.owner.Store.ResolveCursor(ctx, spacestore.Stream{Page: f.Page, ID: c.Stream, Epoch: epoch}, c.Namespace, cursor, f.Type == "ack"); err != nil {
			return nil, err
		}
		positions[key] = cursor
	}
	return positions, nil
}
