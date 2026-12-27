package colabstore

import (
	"context"
	"crypto/sha256"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// CheckpointPair installs both namespaces atomically. A new replica can
// start from the original writer's signed pair without inventing receipts.
func (s *Store) CheckpointPair(ctx context.Context, key *Keyring, base *PageSnapshot, pair [2]Envelope, signer *string) error {
	return s.checkpointPair(ctx, key, base, pair, signer, false)
}

// CollectedPair installs a pair whose content dropped what was deleted. It
// refuses with ErrConflict unless the page still qualifies for collection.
func (s *Store) CollectedPair(ctx context.Context, key *Keyring, base *PageSnapshot, pair [2]Envelope) error {
	return s.checkpointPair(ctx, key, base, pair, nil, true)
}

func (s *Store) checkpointPair(ctx context.Context, key *Keyring, base *PageSnapshot, pair [2]Envelope, signer *string, collect bool) error {
	first, second := pair[0], pair[1]
	stream := first.Stream
	if !first.valid() || !second.valid() || first.Namespace != Content || second.Namespace != Own || second.Stream != stream || first.Sequence != second.Sequence || first.Previous != second.Previous || stream.Page != base.Authority.Page || stream.Epoch != base.Authority.Policy.Epoch {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	current, err := snapshot(ctx, tx, key, stream.Page)
	if err != nil {
		return err
	}
	if err = refuseDue(ctx, tx, stream.Page); err != nil {
		return err
	}
	if !current.same(base) {
		return ErrConflict
	}
	if collect {
		if err = fenceCollection(ctx, tx, current, base); err != nil {
			return err
		}
	}
	epoch, seq := stream.epochKey(), sequence(first.Sequence)
	st := current.Streams[stream.ID]
	if st == nil {
		if signer != nil {
			return ErrGap
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO streams(page,epoch,stream) VALUES (?,?,?)", stream.Page, epoch, stream.ID); err != nil {
			return err
		}
	} else if st.Last != first.Sequence || st.Hash != first.Previous {
		return ErrGap
	}
	for _, e := range pair {
		if st != nil {
			if _, err = checkpointIn(ctx, tx, e, signer); err != nil {
				return err
			}
			continue
		}
		obj, err := colabmodel.ParseObjectBytes(e.Bytes)
		if err != nil {
			return err
		}
		header, err := obj.Header()
		if err != nil {
			return err
		}
		c := header.Context
		rev, _ := colabmodel.Decimal(c.MembershipRevision, false)
		cert, err := current.Authority.Writer(current.Devices[stream.ID], stream.ID, string(e.Namespace), rev, nil)
		if err != nil {
			return err
		}
		hash, err := obj.Hash()
		n, _ := colabmodel.Decimal(c.StreamSeq, false)
		if err != nil || hash != e.Hash || c.Kind != "checkpoint" || c.Namespace != string(e.Namespace) || c.Space != key.space || c.Page != stream.Page || c.Epoch != epoch || c.AuthorDevice != stream.ID || n != e.Sequence || c.PrevHash != e.Previous {
			return ErrInvalid
		}
		if _, err = obj.OpenObject(c, current.Secret, cert.SigningKey); err != nil {
			return err
		}
		digest := sha256.Sum256(e.Bytes)
		if _, err = tx.ExecContext(ctx, `INSERT INTO checkpoints(page,epoch,stream,namespace,seq,hash,digest,head,payload) VALUES(?,?,?,?,?,?,?,?,?)`, stream.Page, epoch, stream.ID, e.Namespace, seq, e.Hash[:], digest[:], e.Previous[:], e.Bytes); err != nil {
			return err
		}
	}
	if err = pruneCheckpointPrefix(ctx, tx, []any{stream.Page, epoch, stream.ID, seq}); err != nil {
		return err
	}
	if err = s.capacity(ctx, tx, stream.Page, 0, 0); err != nil {
		return err
	}
	return tx.Commit()
}
