package colabstore

import (
	"context"
	"database/sql"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"strconv"
)

type admittedDevice struct {
	binding
	chain *colabmodel.CertificateChain
}

func (s *Store) admitDevice(ctx context.Context, tx *sql.Tx, key *Keyring, c DeviceContext, page string, epoch uint64) (*colabmodel.Authority, admittedDevice, error) {
	var empty admittedDevice
	if _, err := c.PageKey(); err != nil {
		return nil, empty, err
	}
	b, err := loadBinding(ctx, tx, c)
	if err != nil {
		return nil, empty, ErrDenied
	}
	a, err := readLog(ctx, tx, key, page)
	if err != nil {
		return nil, empty, err
	}
	if a.Policy.Deleted {
		return nil, empty, ErrDenied
	}
	if page != colabmodel.SpaceScopePage {
		if a.Policy.Epoch != epoch {
			return nil, empty, ErrStaleEpoch
		}
		if err = current(ctx, tx, Stream{Page: page, Epoch: epoch}); err != nil {
			return nil, empty, err
		}
	}
	cert, chain, err := checkBinding(ctx, tx, a, b)
	now := uint64(s.now().UnixMilli())
	if err != nil || now < cert.IssuedAt || now >= cert.ExpiresAt || a.RevokedDevice(c.ID) {
		return nil, empty, ErrDenied
	}
	if b.Context.Revision < c.Revision {
		b.Context = c
		if err = saveBinding(ctx, tx, b); err != nil {
			return nil, empty, err
		}
	}
	return a, admittedDevice{b, chain}, nil
}

func (s *Store) AdmitDevice(ctx context.Context, key *Keyring, c DeviceContext, page string, epoch uint64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, _, err = s.admitDevice(ctx, tx, key, c, page, epoch); err != nil {
		return err
	}
	return tx.Commit()
}

// AppendDevice keeps live admission, signed routing, replay and fork freezes
// in the same immediate transaction. An update returns the verified writer
// chain for live subscribers. Sync never decodes the Yjs payload.
func (s *Store) AppendDevice(ctx context.Context, key *Keyring, c DeviceContext, e Envelope, checkpoint bool) (Accepted, *colabmodel.CertificateChain, error) {
	if !e.valid() || e.Stream.ID != c.ID || e.Stream.Page == colabmodel.SpaceScopePage {
		return 0, nil, ErrInvalid
	}
	obj, err := colabmodel.ParseObjectBytes(e.Bytes)
	if err != nil {
		return 0, nil, ErrInvalid
	}
	h, err := obj.Header()
	if err != nil || h.CoveredDevice != nil {
		return 0, nil, ErrInvalid
	}
	hash, err := obj.Hash()
	if err != nil || hash != e.Hash {
		return 0, nil, ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback()
	a, b, err := s.admitDevice(ctx, tx, key, c, e.Stream.Page, e.Stream.Epoch)
	if err != nil {
		return 0, nil, err
	}
	kind := "update"
	if checkpoint {
		kind = "checkpoint"
	}
	expected := colabmodel.ObjectContext{Space: key.space, Page: e.Stream.Page, Epoch: e.Stream.epochKey(), Kind: kind, Namespace: string(e.Namespace), AuthorDevice: c.ID, MembershipRevision: h.Context.MembershipRevision, StreamSeq: strconv.FormatUint(e.Sequence, 10), PrevHash: e.Previous}
	if !a.Policy.Writable() || h.Context != expected || !obj.VerifyAuthor(b.Signing) {
		return 0, nil, ErrDenied
	}
	// An admitted owner may have sealed this before a same-epoch share
	// change. Require fresh proof without reporting a loss of access.
	cert, err := b.chain.Certificate()
	if err != nil {
		return 0, nil, ErrDenied
	}
	if err = admitCitation(a, cert, h.Context.MembershipRevision); err != nil {
		return 0, nil, err
	}
	if checkpoint {
		accepted, err := s.commitCheckpoint(ctx, tx, e, nil)
		return accepted, nil, err
	}
	accepted, err := s.appendIn(ctx, tx, e, false)
	if err != nil {
		return 0, nil, err
	}
	if err = tx.Commit(); err != nil {
		return 0, nil, err
	}
	if accepted == 0 {
		return 0, nil, ErrConflict
	}
	return accepted, b.chain, nil
}

// admitCitation decides whether a write may cite this revision. Who may write
// is already decided at the head of the same log, so the citation only has to
// hold every statement that can concern the page or its writer.
func admitCitation(a *colabmodel.Authority, cert colabmodel.Certificate, revision string) error {
	issued, valid := colabmodel.Decimal(cert.MembershipRevision, false)
	cited, ok := colabmodel.Decimal(revision, false)
	if !valid || !ok || cited < issued || cited > a.Head.Revision {
		return ErrDenied
	}
	if !a.UnrelatedSince(cited) {
		return ErrResync
	}
	return nil
}

type Bootstrap struct {
	Snapshot          *PageSnapshot
	Statements, Wraps []string
}

// BootstrapOwner returns only this device's and its management member's
// envelopes. The membership rows were authenticated by snapshot in this tx.
func (s *Store) BootstrapOwner(ctx context.Context, key *Keyring, c DeviceContext, page string, epoch, after uint64) (*Bootstrap, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	a, b, err := s.admitDevice(ctx, tx, key, c, page, epoch)
	if err != nil {
		return nil, err
	}
	if err = forwardWraps(ctx, tx, key, b.binding, a.Head.Revision); err != nil {
		return nil, err
	}
	result, err := bootstrapPage(ctx, tx, key, a, page, epoch, after, wrapTarget{c.ID, b.Encryption, "member", a.Head.OwnerMember.ID, a.Head.OwnerMember.EncryptionKey})
	if err != nil {
		return nil, err
	}
	return result, tx.Commit()
}

// wrapTarget names whose epoch keys a catch-up carries: a device and one
// principal. A zero kind carries none, as for a public reader.
type wrapTarget struct {
	device    string
	deviceKey [32]byte
	kind, id  string
	key       [32]byte
}

func bootstrapPage(ctx context.Context, tx *sql.Tx, key *Keyring, a *colabmodel.Authority, page string, epoch, after uint64, target wrapTarget) (*Bootstrap, error) {
	if after > a.Head.Revision {
		return nil, ErrResync
	}
	p, err := snapshot(ctx, tx, key, page)
	if err != nil {
		return nil, err
	}
	result := &Bootstrap{Snapshot: p}
	rows, err := tx.QueryContext(ctx, "SELECT envelope FROM membership_log WHERE revision>? ORDER BY revision", sequence(after))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	total := 0
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		total += len(raw)
		if total > pageBytes {
			return nil, ErrCapacity
		}
		result.Statements = append(result.Statements, b64(raw))
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if target.kind == "" {
		return result, nil
	}
	rows, err = tx.QueryContext(ctx, `SELECT envelope FROM wraps WHERE page=? AND epoch<=? AND revision<=?
 AND ((kind='device' AND recipient=?) OR (kind=? AND recipient=?))
 AND epoch IN (SELECT epoch FROM epoch_secrets WHERE page=? AND epoch<=? ORDER BY epoch DESC LIMIT 64)
 ORDER BY epoch,kind,recipient,revision LIMIT 513`, page, sequence(epoch), sequence(a.Head.Revision), target.device, target.kind, target.id, page, sequence(epoch))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		if len(raw) > 2048 || len(result.Wraps) >= 512 {
			return nil, ErrCapacity
		}
		w, err := colabmodel.ParseWrapJSON(raw)
		if err != nil || w.VerifyOwner(key.owner) != nil {
			return nil, ErrInvalid
		}
		h, err := w.Header()
		n, ok := colabmodel.Decimal(h.Epoch, false)
		if err != nil || !ok || n > epoch || h.Space != key.space || h.Page != page || !(h.RecipientKind == "device" && h.RecipientID == target.device && h.RecipientKey == target.deviceKey || h.RecipientKind == target.kind && h.RecipientID == target.id && h.RecipientKey == target.key) {
			return nil, ErrInvalid
		}
		if !a.Policy.CurrentHistory || n == epoch {
			result.Wraps = append(result.Wraps, b64(raw))
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return result, nil
}

// ManagementSigner returns the registered signing key of an admitted owner
// device, the only key a browser management request may be signed with.
func (s *Store) ManagementSigner(ctx context.Context, key *Keyring, c DeviceContext) ([32]byte, error) {
	// Only a browser of this machine manages the space.
	if _, err := c.Key(); err != nil {
		return [32]byte{}, err
	}
	return s.signer(ctx, key, c)
}

// HubManagerSigner is ManagementSigner for a browser on another machine that the
// owner lets manage the pages of a hub. Only a hub's serve asks for it, for the few operations it
// names.
func (s *Store) HubManagerSigner(ctx context.Context, key *Keyring, c DeviceContext) ([32]byte, error) {
	if !c.HubManager() {
		return [32]byte{}, ErrDenied
	}
	return s.signer(ctx, key, c)
}

func (s *Store) signer(ctx context.Context, key *Keyring, c DeviceContext) ([32]byte, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return [32]byte{}, err
	}
	defer tx.Rollback()
	_, b, err := s.admitDevice(ctx, tx, key, c, colabmodel.SpaceScopePage, 0)
	if err != nil {
		return [32]byte{}, err
	}
	return b.Signing, tx.Commit()
}
