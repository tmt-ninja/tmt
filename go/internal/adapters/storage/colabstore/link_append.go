package colabstore

import (
	"context"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// AppendLink stores one original a link session wrote to its own stream:
// an editor's edit request or a commenter's comment. The chain is the
// link device's, as its reader session verified it; the owner log decides
// what that link may write now. Link writers share a link, so a race at a
// taken sequence is declined, never frozen.
func (s *Store) AppendLink(ctx context.Context, key *Keyring, chain *colabmodel.CertificateChain, e Envelope, now uint64) (Accepted, error) {
	if chain == nil || !e.valid() || e.Namespace != Own || e.Stream.Page == colabmodel.SpaceScopePage {
		return 0, ErrInvalid
	}
	obj, err := colabmodel.ParseObjectBytes(e.Bytes)
	if err != nil {
		return 0, ErrInvalid
	}
	h, err := obj.Header()
	if err != nil || h.CoveredDevice != nil {
		return 0, ErrInvalid
	}
	hash, err := obj.Hash()
	if err != nil || hash != e.Hash {
		return 0, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	a, err := readLog(ctx, tx, key, e.Stream.Page)
	if err != nil {
		return 0, err
	}
	if a.Policy.Epoch != e.Stream.Epoch {
		return 0, ErrDenied
	}
	cert, err := a.Writer(chain, e.Stream.ID, string(Own), a.Head.Revision, &now)
	if err != nil {
		return 0, ErrDenied
	}
	expected := colabmodel.ObjectContext{Space: key.space, Page: e.Stream.Page, Epoch: e.Stream.epochKey(), Kind: "update", Namespace: string(Own), AuthorDevice: e.Stream.ID, MembershipRevision: h.Context.MembershipRevision, StreamSeq: strconv.FormatUint(e.Sequence, 10), PrevHash: e.Previous}
	if h.Context != expected || !obj.VerifyAuthor(cert.SigningKey) {
		return 0, ErrDenied
	}
	if err = admitCitation(a, cert, h.Context.MembershipRevision); err != nil {
		return 0, err
	}
	accepted, err := s.appendIn(ctx, tx, e, true)
	if err != nil {
		return 0, err
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	if accepted == 0 {
		return 0, ErrConflict
	}
	return accepted, nil
}
