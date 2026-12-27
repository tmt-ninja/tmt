package spacestore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
	"maps"
	"reflect"
	"slices"
	"strconv"
)

type PageSnapshot struct {
	Authority            *pagemodel.Authority
	Revision             string
	Secret               [32]byte
	Descriptor, Baseline []byte
	Revoked              map[string]bool
	Devices              map[string]*pagemodel.CertificateChain
	Guests               map[string]bool // the hub's writers for guests
	Cuts                 []pagemodel.StreamCut
	Streams              map[string]*PageStream
	Frozen               bool
}
type PageStream struct {
	Last        uint64
	Hash        [32]byte
	Checkpoints map[Namespace]Envelope
	Updates     []Envelope
	Anchors     map[uint64]Envelope
}

// OwnerDevice reports whether the writer certificate belongs to the owner. The
// hub certifies a guest's writer as well, but what it signs is not the owner's.
// Callers check revocation separately when admitting new writes.
func (p *PageSnapshot) OwnerDevice(id string) bool {
	chain := p.Devices[id]
	if chain == nil || p.Guests[id] {
		return false
	}
	cert, err := chain.Certificate()
	return err == nil && cert.IssuerKind == "member" && cert.IssuerID == p.Authority.Head.OwnerMember.ID
}

func (s *Store) Snapshot(ctx context.Context, key *Keyring, page string) (*PageSnapshot, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return snapshot(ctx, tx, key, page)
}

func readLog(ctx context.Context, tx *sql.Tx, key *Keyring, page string) (*pagemodel.Authority, error) {
	log, err := readMembership(ctx, tx, key)
	if err != nil {
		return nil, err
	}
	a, err := log.Fold(page)
	if err != nil {
		return nil, err
	}
	list, err := ended(ctx, tx)
	if err != nil {
		return nil, err
	}
	for _, e := range list {
		a.End(e.Kind, e.ID)
	}
	return a, nil
}

// Cache only the most recent verified log for this key. Every transaction
// compares all rows in order, including their exact bytes and stored hashes.
// A rollback, replacement or changed head cannot supply cached authority.
type membershipLog struct {
	raw      [][]byte
	verified *pagemodel.VerifiedLog
}

func readMembership(ctx context.Context, tx *sql.Tx, key *Keyring) (*pagemodel.VerifiedLog, error) {
	member, err := key.ManagementMember()
	if err != nil {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT revision,hash,envelope FROM membership_log ORDER BY revision")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	previous := key.membership.Load()
	var log membershipLog
	var hashes [][32]byte
	size := 0
	for rows.Next() {
		var revision string
		var hash, raw []byte
		if err = rows.Scan(&revision, &hash, &raw); err != nil {
			return nil, err
		}
		i := len(log.raw)
		if len(hash) != 32 || revision != sequence(uint64(i+1)) {
			return nil, ErrInvalid
		}
		if previous != nil && (i >= len(previous.raw) || !bytes.Equal(previous.raw[i], raw)) {
			previous = nil
		}
		log.raw = append(log.raw, raw)
		hashes = append(hashes, [32]byte(hash))
		size += len(raw)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	reused := previous != nil && len(previous.raw) == len(log.raw)
	if reused {
		log.verified = previous.verified
	} else {
		log.verified, err = pagemodel.VerifyLog(key.space, key.owner, member, log.raw)
		if err != nil {
			return nil, err
		}
	}
	if !log.verified.MatchesHashes(hashes) {
		return nil, ErrInvalid
	}
	head := log.verified.Head()
	var pinned bool
	err = tx.QueryRowContext(ctx, `SELECT space=? AND root=? AND revision=? AND hash=? AND member_id=? AND member_sign=? AND member_enc=? FROM owner_state WHERE singleton=1`, key.space, key.owner[:], sequence(head.Revision), head.Hash[:], member.ID, member.SigningKey[:], member.EncryptionKey[:]).Scan(&pinned)
	if err != nil {
		return nil, err
	}
	if !pinned {
		return nil, ErrInvalid
	}
	if !reused && size <= pageBytes {
		key.membership.Store(&log)
	}
	return log.verified, nil
}

func snapshot(ctx context.Context, tx *sql.Tx, key *Keyring, page string) (*PageSnapshot, error) {
	a, err := readLog(ctx, tx, key, page)
	if err != nil {
		return nil, err
	}
	if err = current(ctx, tx, Stream{Page: page, Epoch: a.Policy.Epoch}); err != nil {
		return nil, err
	}
	return loadSnapshot(ctx, tx, a)
}

// CheckHistoryRead rechecks both admission and the current revision in
// one transaction before releasing each detached frame.
func (s *Store) CheckHistoryRead(ctx context.Context, key *Keyring, device DeviceContext, page string, live uint64, revision string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	a, _, err := s.admitDevice(ctx, tx, key, device, page, live)
	if err != nil {
		return err
	}
	rev, err := listedRevision(ctx, tx, a)
	if err != nil {
		return err
	}
	if rev == "" || rev != revision || a.Policy.CurrentHistory {
		return ErrConflict
	}
	return tx.Commit()
}

// OwnerHistory binds an earlier epoch's ciphertext to a currently admitted
// owner and a live page revision. It never advances a live stream cursor.
func (s *Store) OwnerHistory(ctx context.Context, key *Keyring, device DeviceContext, page string, live, epoch uint64) (*PageSnapshot, string, error) {
	if !device.Owner || epoch == 0 || epoch >= live || live-epoch >= 64 {
		return nil, "", ErrDenied
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback()
	a, _, err := s.admitDevice(ctx, tx, key, device, page, live)
	if err != nil {
		return nil, "", err
	}
	rev, err := listedRevision(ctx, tx, a)
	if err != nil {
		return nil, "", err
	}
	if rev == "" {
		return nil, "", ErrDenied
	}
	policy, err := a.RetainedPolicy(epoch)
	if err != nil {
		return nil, "", ErrDenied
	}
	a.Policy = policy
	p, err := loadSnapshot(ctx, tx, a)
	if err != nil {
		return nil, "", err
	}
	return p, rev, tx.Commit()
}

// EarlierPage is the page as its key of epoch last held it, for the owner's own
// count of files. A page whose history is not shared keeps no such state.
func (s *Store) EarlierPage(ctx context.Context, key *Keyring, page string, epoch uint64) (*PageSnapshot, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	a, err := readLog(ctx, tx, key, page)
	if err != nil {
		return nil, err
	}
	if a.Policy, err = a.RetainedPolicy(epoch); err != nil {
		return nil, err
	}
	return loadSnapshot(ctx, tx, a)
}

func loadSnapshot(ctx context.Context, tx *sql.Tx, a *pagemodel.Authority) (*PageSnapshot, error) {
	page := a.Page
	var err error
	p := &PageSnapshot{Authority: a, Revoked: map[string]bool{}, Devices: map[string]*pagemodel.CertificateChain{}, Guests: map[string]bool{}, Streams: map[string]*PageStream{}}
	epoch := a.Policy.Epoch
	scope := Stream{Page: page, Epoch: epoch}
	var secret []byte
	if err = tx.QueryRowContext(ctx, "SELECT secret FROM epoch_secrets WHERE page=? AND epoch=?", page, sequence(epoch)).Scan(&secret); err != nil {
		return nil, err
	}
	if len(secret) != 32 {
		return nil, ErrInvalid
	}
	p.Secret = [32]byte(secret)
	err = tx.QueryRowContext(ctx, "SELECT descriptor,envelope FROM baselines WHERE page=? AND epoch=?", page, sequence(epoch)).Scan(&p.Descriptor, &p.Baseline)
	if err != nil && !(errors.Is(err, sql.ErrNoRows) && epoch == 1) {
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT d.id,d.record,COALESCE(r.revoked,0) FROM devices d LEFT JOIN device_registrations r ON d.id=r.device_id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var revoked bool
		var raw []byte
		if err = rows.Scan(&id, &raw, &revoked); err != nil {
			return nil, err
		}
		var device struct {
			Chain   []byte
			Revoked bool
			Guest   string
		}
		if json.Unmarshal(raw, &device) != nil {
			return nil, ErrInvalid
		}
		chain, err := pagemodel.ParseCertificateChain(device.Chain)
		if err != nil {
			return nil, err
		}
		cert, err := chain.Certificate()
		if err != nil || cert.DeviceID != id || cert.Space != a.Space {
			return nil, ErrInvalid
		}
		p.Devices[id] = chain
		if device.Guest != "" {
			p.Guests[id] = true
		}
		if revoked || device.Revoked {
			p.Revoked[id] = true
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	rows, err = tx.QueryContext(ctx, "SELECT stream,frozen FROM streams WHERE page=? AND epoch=?", page, scope.epochKey())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var frozen bool
		if err = rows.Scan(&id, &frozen); err != nil {
			return nil, err
		}
		if !pagemodel.ValidGeneratedID(id) || len(p.Streams) >= 256 {
			return nil, ErrInvalid
		}
		p.Frozen = p.Frozen || frozen
		p.Streams[id] = &PageStream{Checkpoints: map[Namespace]Envelope{}, Anchors: map[uint64]Envelope{}}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	for _, id := range slices.Sorted(maps.Keys(p.Streams)) {
		scope.ID = id
		if err = p.Streams[id].load(ctx, tx, scope); err != nil {
			return nil, err
		}
	}
	p.Cuts = p.streamCuts()
	p.Revision, err = a.Revision(p.Cuts)
	return p, err
}

func (st *PageStream) load(ctx context.Context, tx *sql.Tx, scope Stream) error {
	rows, err := tx.QueryContext(ctx, `SELECT c.namespace,c.seq,c.hash,c.digest,c.head,c.payload,c.signer FROM (VALUES('content'),('own')) n
 JOIN checkpoints c ON c.page=?1 AND c.epoch=?2 AND c.stream=?3 AND c.namespace=n.column1
 AND c.seq=(SELECT max(seq) FROM checkpoints WHERE page=?1 AND epoch=?2 AND stream=?3 AND namespace=n.column1)`, scope.Page, scope.epochKey(), scope.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	anchors := map[uint64]bool{}
	for rows.Next() {
		var ns Namespace
		var seq string
		var hash, digest, head, payload []byte
		var signer sql.NullString
		if err = rows.Scan(&ns, &seq, &hash, &digest, &head, &payload, &signer); err != nil {
			return err
		}
		n, err := strconv.ParseUint(seq, 10, 64)
		if err != nil || len(hash) != 32 || len(head) != 32 || !intact(payload, hash, digest) {
			return ErrInvalid
		}
		cp := Envelope{scope, ns, n, [32]byte(hash), [32]byte(head), payload}
		if !cp.valid() {
			return ErrInvalid
		}
		st.Checkpoints[ns] = cp
		if signer.Valid {
			anchors[n] = true
		}
		if n == st.Last && st.Hash != cp.Previous {
			return ErrConflict
		}
		if n > st.Last {
			st.Last = n
			st.Hash = cp.Previous
		}
	}
	if err = rows.Err(); err != nil {
		return err
	}
	// Every receipt below the cut is covered in both namespaces, and no longer
	// needed here. Only the one before the cut still names its predecessor.
	cut := min(st.Checkpoints[Content].Sequence, st.Checkpoints[Own].Sequence)
	rows, err = tx.QueryContext(ctx, `SELECT namespace,seq,hash,digest,payload FROM receipts WHERE page=? AND epoch=? AND stream=? AND seq>=? ORDER BY seq`, scope.Page, scope.epochKey(), scope.ID, sequence(max(cut, 1)-1))
	if err != nil {
		return err
	}
	defer rows.Close()
	var prev [32]byte
	var last uint64
	for rows.Next() {
		var ns Namespace
		var seq string
		var hash, digest, payload []byte
		if err = rows.Scan(&ns, &seq, &hash, &digest, &payload); err != nil {
			return err
		}
		n, err := strconv.ParseUint(seq, 10, 64)
		if err != nil || len(hash) != 32 || n == 0 {
			return ErrInvalid
		}
		if n != last+1 {
			// A replica that started at a pair never had the earlier receipts.
			// A later fold retains just the anchor at its covered boundary.
			if n == st.Last+1 {
				prev = st.Hash
			} else if n > cut {
				return ErrGap
			}
		}
		e := Envelope{scope, ns, n, [32]byte(hash), prev, payload}
		for _, cp := range st.Checkpoints {
			if cp.Sequence == n && cp.Previous != e.Hash {
				return ErrConflict
			}
		}
		if n > st.Checkpoints[ns].Sequence || anchors[n] {
			if !e.valid() || !intact(payload, hash, digest) {
				return ErrInvalid
			}
			if anchors[n] {
				st.Anchors[n] = e
			}
			if n > st.Checkpoints[ns].Sequence {
				st.Updates = append(st.Updates, e)
			}
		}
		last = n
		prev = e.Hash
		if n > st.Last {
			st.Last = n
			st.Hash = e.Hash
		}
	}
	return rows.Err()
}
func (p *PageSnapshot) streamCuts() []pagemodel.StreamCut {
	ids := slices.Sorted(maps.Keys(p.Streams))
	var cuts []pagemodel.StreamCut
	for _, ns := range []Namespace{Content, Own} {
		for _, id := range ids {
			st := p.Streams[id]
			cp, ok := st.Checkpoints[ns]
			seq, hash := cp.Sequence, cp.Previous
			cut := pagemodel.StreamCut{Namespace: string(ns), StreamID: id, CheckpointSeq: strconv.FormatUint(seq, 10)}
			if ok {
				cut.CheckpointHash = &cp.Hash
			}
			for _, e := range st.Updates {
				if e.Namespace == ns && e.Sequence > seq {
					seq = e.Sequence
					hash = e.Hash
				}
			}
			cut.TailHeadSeq = strconv.FormatUint(seq, 10)
			cut.TailHeadHash = hash
			cuts = append(cuts, cut)
		}
	}
	return cuts
}

// ContentRevision names the page as Revision does, leaving out what people
// and agents say about it: it moves with the content of any writer, the epoch
// and the page head, and not with a comment or an answer. A stream that
// never wrote content is left out, so a device's first comment changes nothing.
func (p *PageSnapshot) ContentRevision() (string, error) {
	return p.Authority.Revision(contentCuts(p.Cuts))
}

func contentCuts(cuts []pagemodel.StreamCut) (content []pagemodel.StreamCut) {
	for _, cut := range cuts {
		if cut.Namespace == string(Content) && cut.TailHeadSeq != "0" {
			content = append(content, cut)
		}
	}
	return content
}

func (p *PageSnapshot) same(other *PageSnapshot) bool {
	return !p.Frozen && !other.Frozen && p.Revision == other.Revision && p.Secret == other.Secret && reflect.DeepEqual(p.Devices, other.Devices) && bytes.Equal(p.Baseline, other.Baseline) && bytes.Equal(p.Descriptor, other.Descriptor)
}

// EarlierSecret returns an earlier epoch's retained secret, for the owner's
// re-seal of assets sealed before the page's last epoch advance.
func (s *Store) EarlierSecret(ctx context.Context, key *Keyring, page string, epoch uint64) ([32]byte, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return [32]byte{}, err
	}
	defer tx.Rollback()
	a, err := readLog(ctx, tx, key, page)
	if err != nil {
		return [32]byte{}, err
	}
	if epoch == 0 || epoch >= a.Policy.Epoch {
		return [32]byte{}, ErrInvalid
	}
	var secret []byte
	if err = tx.QueryRowContext(ctx, "SELECT secret FROM epoch_secrets WHERE page=? AND epoch=?", page, sequence(epoch)).Scan(&secret); err != nil {
		return [32]byte{}, err
	}
	if len(secret) != 32 {
		return [32]byte{}, ErrInvalid
	}
	return [32]byte(secret), nil
}
