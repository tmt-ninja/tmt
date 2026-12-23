package colabstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// DeviceContext is supplied only by the Remote door over the private socket.
type DeviceContext struct {
	ID         string `json:"deviceId"`
	Kind       string `json:"kind"`
	Origin     string `json:"origin"`
	Name       string `json:"name"`
	PublicKey  string `json:"publicKey"`
	Owner      bool   `json:"owner"`
	Revision   uint64 `json:"grantRevision"`
	MemberID   string `json:"memberId,omitzero"`
	MemberRole string `json:"memberRole,omitzero"`
	MemberKind string `json:"memberKind,omitzero"`
	// Confirmed is a network device whose key the owner compared on this machine.
	Confirmed bool `json:"confirmed,omitzero"`
	// Manages is a confirmed device that the owner lets manage the pages of a hub.
	Manages bool `json:"manages,omitzero"`
}

func (c DeviceContext) Key() ([32]byte, error) {
	raw, ok := colabmodel.Binary(c.PublicKey, 32)
	if c.MemberID != "" || c.MemberRole != "" || c.MemberKind != "" || c.Confirmed || c.Manages || strings.HasPrefix(c.Origin, "https://") {
		// Registration and owner-device operations require the local owner.
		return [32]byte{}, ErrDenied
	}
	if !c.Owner || c.Revision == 0 || !colabmodel.ValidGeneratedID(c.ID) || !ok || !colabmodel.ValidSigningKey(raw) || c.Kind != "browser" && c.Kind != "addon" && c.Kind != "cli" {
		return [32]byte{}, ErrDenied
	}
	return [32]byte(raw), nil
}

// A network identity is separate from the local owner even when Remote
// calls it an owner. Remote authenticates the context on the private socket.
func (c DeviceContext) validMember() bool {
	if !colabmodel.ValidGeneratedID(c.MemberID) || !colabmodel.ValidGeneratedID(c.ID) ||
		c.Revision == 0 || !remoteprotocol.NetworkOrigin(c.Origin) || c.Manages && !c.Confirmed {
		return false
	}
	key, ok := colabmodel.Binary(c.PublicKey, 32)
	if !ok || !colabmodel.ValidSigningKey(key) {
		return false
	}
	switch c.MemberKind {
	case "person":
		return c.Kind == "browser" && (c.Owner && c.MemberRole == "owner" || !c.Owner && c.MemberRole == "user")
	case "agent":
		return c.Kind == "cli" && !c.Owner && c.MemberRole == "user"
	}
	return false
}

// RemoteOwner is the owner's own browser on another machine: Remote admitted it
// to the network as the owner, and the owner confirmed its key on this machine.
// It reads, edits and comments on pages. Whatever manages the space stays with
// the local owner.
func (c DeviceContext) RemoteOwner() bool {
	return c.validMember() && c.MemberKind == "person" && c.Owner && c.Confirmed
}

// HubManager is a RemoteOwner that also got the manage right on this machine.
// The right is asked for by operation, and it makes no local owner of it.
func (c DeviceContext) HubManager() bool { return c.RemoteOwner() && c.Manages }

// PageKey is the key of a device that works on every page as the owner.
func (c DeviceContext) PageKey() ([32]byte, error) {
	if !c.RemoteOwner() {
		return c.Key()
	}
	raw, _ := colabmodel.Binary(c.PublicKey, 32)
	return [32]byte(raw), nil
}

// GuestKey is the key of a person's browser that Remote admitted to the network,
// and that is not the owner's.
func (c DeviceContext) GuestKey() (key [32]byte, ok bool) {
	if !c.validMember() || c.MemberKind != "person" || c.Owner {
		return key, false
	}
	raw, ok := colabmodel.Binary(c.PublicKey, 32)
	copy(key[:], raw)
	return key, ok
}

// PageRole resolves an authenticated member's current grant on one page.
// A missing grant has no role. No resolver is installed by the local serve.
type PageRole func(ctx context.Context, memberID, pageID string) (string, error)

// MemberOperation describes the permission required by one page operation.
type MemberOperation uint8

const (
	MemberRead MemberOperation = iota + 1
	MemberEdit
	MemberDiscuss // Human comments and answers in the own stream.
)

// AdmitMember checks page policy for an authenticated Remote principal. This
// does not issue a device certificate, return keys, or authorize owner APIs.
// Epoch 0 stands for the page's current one, for a guest, who has no page key.
func (s *Store) AdmitMember(ctx context.Context, key *Keyring, c DeviceContext, page string, epoch uint64, op MemberOperation, lookup PageRole) error {
	if lookup == nil || !c.validMember() || !colabmodel.ValidGeneratedID(page) || page == colabmodel.SpaceScopePage {
		return ErrDenied
	}
	// Resolve before opening the snapshot so the provider can use its own
	// store. Grant changes and writes serialize under the serve's writer lock.
	role, err := lookup(ctx, c.MemberID, page)
	if err != nil {
		return err
	}
	switch op {
	case MemberRead:
		if role != "viewer" && role != "commenter" && role != "editor" {
			return ErrDenied
		}
	case MemberEdit:
		if role != "editor" {
			return ErrDenied
		}
	case MemberDiscuss:
		if c.Kind != "browser" || role != "commenter" && role != "editor" {
			return ErrDenied
		}
	default:
		return ErrDenied
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	a, err := readLog(ctx, tx, key, page)
	if err != nil {
		return err
	}
	if c.MemberID == a.Head.OwnerMember.ID || a.Policy.Deleted || a.RevokedDevice(c.ID) ||
		op != MemberRead && !a.Policy.Writable() {
		return ErrDenied
	}
	if epoch == 0 {
		epoch = a.Policy.Epoch
	}
	if a.Policy.Epoch != epoch {
		return ErrStaleEpoch
	}
	if err = current(ctx, tx, Stream{Page: page, Epoch: epoch}); err != nil {
		return err
	}
	return refuseRevoked(ctx, tx, c.ID)
}

var ErrDenied = errors.New("Colab device access denied")

type Registration struct {
	ID   string                 `json:"deviceId"`
	Sign colabmodel.DeviceProof `json:"sign"`
	Enc  colabmodel.DeviceProof `json:"enc"`
}
type binding struct {
	Context    DeviceContext `json:"context"`
	Signing    [32]byte      `json:"signing"`
	Encryption [32]byte      `json:"encryption"`
	Outcome    []int         `json:"outcome"`
}

func deviceChain(ctx context.Context, tx *sql.Tx, id string) (*colabmodel.CertificateChain, error) {
	var record []byte
	if err := tx.QueryRowContext(ctx, "SELECT record FROM devices WHERE id=?", id).Scan(&record); err != nil {
		return nil, err
	}
	var d struct {
		Chain   []byte
		Revoked bool
	}
	if json.Unmarshal(record, &d) != nil || d.Revoked {
		return nil, ErrDenied
	}
	return colabmodel.ParseCertificateChain(d.Chain)
}

func (s *Store) LocalWriter(ctx context.Context, key *Keyring) (string, [32]byte, error) {
	return s.derivedWriter(ctx, key, "")
}

// GuestWriter is the device that the hub signs a member's comments with. It
// never speaks for the owner: see PageSnapshot.OwnerDevice.
func (s *Store) GuestWriter(ctx context.Context, key *Keyring, member string) (string, [32]byte, error) {
	if !colabmodel.ValidGeneratedID(member) {
		return "", [32]byte{}, ErrInvalid
	}
	return s.derivedWriter(ctx, key, member)
}

func (s *Store) derivedWriter(ctx context.Context, key *Keyring, guest string) (string, [32]byte, error) {
	var zero [32]byte
	if key.closed {
		return "", zero, ErrDenied
	}
	derive := func() (string, [32]byte, [32]byte, error) { return colabmodel.LocalWriter(key.seed, key.space) }
	if guest != "" {
		derive = func() (string, [32]byte, [32]byte, error) { return colabmodel.GuestWriter(key.seed, key.space, guest) }
	}
	id, seed, enc, err := derive()
	if err != nil {
		return "", zero, err
	}
	defer clear(seed[:])
	sign := colabmodel.SigningPublicKey(seed)
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", zero, err
	}
	defer tx.Rollback()
	chain, err := deviceChain(ctx, tx, id)
	if errors.Is(err, sql.ErrNoRows) {
		if err = s.issueDevice(ctx, tx, key, id, sign, enc, colabmodel.MaxTimestamp, guest); err != nil {
			return "", zero, err
		}
	} else if err != nil {
		return "", zero, err
	} else {
		cert, err := chain.Certificate()
		if err != nil || cert.SigningKey != sign || cert.EncryptionKey != enc || cert.DeviceID != id || cert.Space != key.space {
			return "", zero, ErrDenied
		}
	}
	if err = tx.Commit(); err != nil {
		return "", zero, err
	}
	return id, seed, nil
}

// RefuseRevoked refuses a device whose revocation this store has recorded,
// whether or not it ever registered. Any other device passes: this is not
// admission, only a floor for reads that answer before registration.
func (s *Store) RefuseRevoked(ctx context.Context, id string) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return refuseRevoked(ctx, tx, id)
}

func refuseRevoked(ctx context.Context, tx *sql.Tx, id string) error {
	var revoked bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM device_registrations WHERE device_id=? AND revoked)", id).Scan(&revoked); err != nil {
		return err
	}
	if revoked {
		return ErrDenied
	}
	_, err := deviceChain(ctx, tx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	return err
}

func loadBinding(ctx context.Context, tx *sql.Tx, c DeviceContext) (binding, error) {
	var b binding
	var raw []byte
	var revoked bool
	var rev string
	if err := tx.QueryRowContext(ctx, "SELECT binding,revoked,grant_revision FROM device_registrations WHERE device_id=?", c.ID).Scan(&raw, &revoked, &rev); err != nil {
		return b, err
	}
	if revoked || json.Unmarshal(raw, &b) != nil || !sameEntry(b.Context, c) || b.Context.ID != c.ID || b.Context.PublicKey != c.PublicKey || b.Context.Revision > c.Revision || rev != sequence(b.Context.Revision) {
		return b, ErrDenied
	}
	return b, nil
}

// A remote owner's registration holds for its member and its origin only. A
// local one keeps its registration when the loopback port changes.
func sameEntry(a, b DeviceContext) bool {
	if a.RemoteOwner() || b.RemoteOwner() {
		return a.RemoteOwner() && b.RemoteOwner() && a.Origin == b.Origin && a.MemberID == b.MemberID
	}
	return true
}

func saveBinding(ctx context.Context, tx *sql.Tx, b binding) error {
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO device_registrations VALUES (?,?,0,?)
 ON CONFLICT(device_id) DO UPDATE SET binding=excluded.binding,grant_revision=excluded.grant_revision`, b.Context.ID, raw, sequence(b.Context.Revision))
	return err
}

func checkBinding(ctx context.Context, tx *sql.Tx, a *colabmodel.Authority, b binding) (colabmodel.Certificate, *colabmodel.CertificateChain, error) {
	chain, err := deviceChain(ctx, tx, b.Context.ID)
	if err != nil {
		return colabmodel.Certificate{}, nil, ErrDenied
	}
	cert, err := chain.Certificate()
	var initial []byte
	if err != nil || cert.DeviceID != b.Context.ID || cert.Space != a.Space || cert.SigningKey != b.Signing || cert.EncryptionKey != b.Encryption || cert.IssuerKind != "member" || cert.IssuerID != a.Head.OwnerMember.ID {
		return cert, nil, ErrDenied
	}
	if err = tx.QueryRowContext(ctx, "SELECT hash FROM membership_log WHERE revision=?", sequence(1)).Scan(&initial); err != nil {
		return cert, nil, err
	}
	if len(initial) != 32 || chain.Verify([32]byte(initial), cert, a.Head.OwnerMember.SigningKey) != nil {
		return cert, nil, ErrDenied
	}
	return cert, chain, nil
}

func (s *Store) Register(ctx context.Context, key *Keyring, c DeviceContext, r Registration) ([]byte, error) {
	remote, err := c.PageKey()
	if err != nil || r.ID != c.ID {
		return nil, ErrDenied
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// Read the clock only once the write transaction is held: a concurrent
	// identical registration that committed first issued its certificate before
	// this read, so this one finds its binding valid and returns the same outcome.
	now := uint64(s.now().UnixMilli())
	sign, err := r.Sign.Verify(remote, "sign", now)
	if err != nil {
		return nil, ErrDenied
	}
	enc, err := r.Enc.Verify(remote, "enc", now)
	if err != nil {
		return nil, ErrDenied
	}
	a, err := bootstrap(ctx, tx, key, colabmodel.SpaceScopePage)
	if err != nil {
		return nil, err
	}
	b, err := loadBinding(ctx, tx, c)
	renew := true
	const day = 24 * 60 * 60 * 1000
	if err == nil {
		if b.Signing != sign || b.Encryption != enc {
			return nil, ErrConflict
		}
		cert, _, err := checkBinding(ctx, tx, a, b)
		if err != nil || now < cert.IssuedAt {
			return nil, ErrDenied
		}
		renew = cert.ExpiresAt < now+30*day || cert.MembershipRevision != "1"
		if renew {
			if _, err = tx.ExecContext(ctx, "DELETE FROM devices WHERE id=?", c.ID); err != nil {
				return nil, err
			}
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	} else if _, err = deviceChain(ctx, tx, c.ID); !errors.Is(err, sql.ErrNoRows) {
		return nil, ErrConflict
	}
	if renew {
		if err = s.issueDevice(ctx, tx, key, c.ID, sign, enc, now+365*day, ""); err != nil {
			return nil, err
		}
	}
	chain, err := deviceChain(ctx, tx, c.ID)
	if err != nil {
		return nil, err
	}
	raw, err := chain.JSON()
	if err != nil {
		return nil, err
	}
	var statement []byte
	if err = tx.QueryRowContext(ctx, "SELECT envelope FROM membership_log WHERE revision=?", sequence(1)).Scan(&statement); err != nil {
		return nil, err
	}
	outcome, err := json.Marshal(map[string]json.RawMessage{"chain": raw, "issuerStatement": statement})
	if err != nil {
		return nil, err
	}
	b = binding{c, sign, enc, make([]int, len(outcome))}
	for i, v := range outcome {
		b.Outcome[i] = int(v)
	}
	if err = saveBinding(ctx, tx, b); err != nil {
		return nil, err
	}
	if err = forwardWraps(ctx, tx, key, b, a.Head.Revision); err != nil {
		return nil, err
	}
	return outcome, tx.Commit()
}

func forwardWraps(ctx context.Context, tx *sql.Tx, key *Keyring, b binding, rev uint64) error {
	rows, err := tx.QueryContext(ctx, `SELECT p.page,p.epoch,s.secret FROM pages p JOIN epoch_secrets s ON s.page=p.page AND s.epoch=printf('%020d',p.epoch)
 WHERE NOT EXISTS(SELECT 1 FROM wraps w WHERE w.page=p.page AND w.epoch=s.epoch AND w.kind='device' AND w.recipient=?) ORDER BY p.page LIMIT 512`, b.Context.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	var membership *colabmodel.VerifiedLog
	for rows.Next() {
		var page, epoch string
		var raw []byte
		if err = rows.Scan(&page, &epoch, &raw); err != nil {
			return err
		}
		if len(raw) != 32 {
			return ErrInvalid
		}
		if membership == nil {
			membership, err = readMembership(ctx, tx, key)
			if err != nil {
				return err
			}
		}
		a, err := membership.Fold(page)
		if err != nil {
			return err
		}
		if a.Policy.Deleted || epoch != strconv.FormatUint(a.Policy.Epoch, 10) {
			continue
		}
		h := colabmodel.WrapHeader{Space: key.space, Page: page, Epoch: epoch, RecipientKind: "device", RecipientID: b.Context.ID, RecipientKey: b.Encryption, SignerKey: key.owner, MembershipRevision: strconv.FormatUint(rev, 10)}
		wrap, err := key.SealWrap(h, [32]byte(raw))
		clear(raw)
		if err != nil {
			return err
		}
		wire, err := wrap.JSON()
		if err != nil {
			return err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO wraps VALUES(?,?,?,?,?,?)", page, sequence(a.Policy.Epoch), "device", b.Context.ID, sequence(rev), wire); err != nil {
			return err
		}
	}
	return rows.Err()
}
