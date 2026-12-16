package colabstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"slices"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// LinkSpec names a link to add. Its keys derive from the borrowed seed, which
// is never stored or returned.
type LinkSpec struct {
	ID, Role string
	Pages    []string
	Seed     [32]byte
}

func (l *LinkSpec) valid() bool {
	if !colabmodel.ValidGeneratedID(l.ID) || !slices.Contains([]string{"viewer", "commenter", "editor"}, l.Role) || len(l.Pages) == 0 || len(l.Pages) > 256 {
		return false
	}
	for i, page := range l.Pages {
		if !colabmodel.ValidGeneratedID(page) || slices.Contains(l.Pages[:i], page) {
			return false
		}
	}
	return true
}

// linkSelection binds the exact grant and derived public keys without retaining the seed.
func linkSelection(key *Keyring, operation string, expected uint64, remove string, add *LinkSpec) ([32]byte, *colabmodel.LinkKeys, error) {
	if !colabmodel.ValidGeneratedID(operation) || remove == "" && add == nil || remove != "" && !colabmodel.ValidGeneratedID(remove) || add != nil && !add.valid() {
		return [32]byte{}, nil, ErrInvalid
	}
	var keys *colabmodel.LinkKeys
	if add != nil {
		var err error
		if keys, err = colabmodel.DeriveLinkKeys(add.Seed, key.space, add.ID); err != nil {
			return [32]byte{}, nil, err
		}
	}
	selected := map[string]any{"remove": remove}
	if add != nil {
		sign, enc := keys.SigningPublic(), keys.Recipient().PublicKey()
		selected["add"] = map[string]any{"linkId": add.ID, "role": add.Role, "pages": add.Pages, "linkSignKey": b64(sign[:]), "linkEncKey": b64(enc[:])}
	}
	raw, err := json.Marshal(selected)
	if err != nil {
		return [32]byte{}, nil, err
	}
	digest := sha256.Sum256(append([]byte("tmt-colab-link-operation-v1\x00"+key.space+"\x00"+strconv.FormatUint(expected, 10)+"\x00"), raw...))
	return digest, keys, nil
}

// RecordedLink checks a frozen retry without signing or rotating any page.
func (s *Store) RecordedLink(ctx context.Context, key *Keyring, operation string, expected uint64, remove string, add *LinkSpec) ([]byte, error) {
	digest, _, err := linkSelection(key, operation, expected, remove, add)
	if err != nil {
		return nil, err
	}
	return s.RecordedTransition(ctx, operation, digest)
}

// ChangeLink adds a link, removes one, or resets one (a removal and its
// replacement) in one owner transaction. A removal cuts the link devices'
// streams and advances every page the link could read, so its old keys open
// nothing new. rotate signs one page's epoch advance and commits it.
func (s *Store) ChangeLink(ctx context.Context, key *Keyring, operation string, expected uint64, remove string, add *LinkSpec, rotate func(*PageSnapshot, CommitRotation) error) ([]byte, error) {
	digest, keys, err := linkSelection(key, operation, expected, remove, add)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if saved, err := recordedTransition(ctx, tx, operation, digest); err != nil || saved != nil {
		return saved, err
	}
	a, err := readLog(ctx, tx, key, colabmodel.SpaceScopePage)
	if err != nil {
		return nil, err
	}
	if a.Head.Revision != expected {
		return nil, ErrConflict
	}
	var statements []json.RawMessage
	wrapLists := [][]json.RawMessage{}
	if add != nil {
		if _, exists := a.Principal("link", add.ID); exists {
			return nil, ErrConflict
		}
		for _, page := range add.Pages {
			log, err := readLog(ctx, tx, key, page)
			if err != nil {
				return nil, err
			}
			if !log.Policy.Writable() {
				return nil, ErrDenied
			}
		}
	}
	if remove != "" {
		grant, ok := a.Principal("link", remove)
		if ok && add != nil && (keys.SigningPublic() == grant.Sign || keys.Recipient().PublicKey() == grant.Enc) {
			return nil, ErrDenied
		}
		var active []string
		if statements, active, err = s.revokeLinkIn(ctx, tx, key, a, remove, statements); err != nil {
			return nil, err
		}
		if statements, wrapLists, err = s.rotateIn(ctx, tx, key, active, rotate, statements, wrapLists); err != nil {
			return nil, err
		}
	}
	if add != nil {
		if a, err = readLog(ctx, tx, key, colabmodel.SpaceScopePage); err != nil {
			return nil, err
		}
		sign, enc := keys.SigningPublic(), keys.Recipient().PublicKey()
		pages, err := json.Marshal(add.Pages)
		if err != nil {
			return nil, err
		}
		body, err := json.Marshal(colabmodel.StatementLinkAdd{LinkID: add.ID, Role: add.Role, LinkSignKey: b64(sign[:]), LinkEncKey: b64(enc[:]), Pages: pages})
		if err != nil {
			return nil, err
		}
		if statements, err = s.appendOwner(ctx, tx, key, a, "link.add", body, statements); err != nil {
			return nil, err
		}
		if a, err = readLog(ctx, tx, key, colabmodel.SpaceScopePage); err != nil {
			return nil, err
		}
		record, err := json.Marshal(map[string]any{"kind": "link", "id": add.ID, "role": add.Role, "signing_key": sign, "encryption_key": enc, "pages": add.Pages, "revoked": false})
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO recipients VALUES ('link',?,?)", add.ID, record); err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO link_admissions VALUES (?,?) ON CONFLICT(link) DO UPDATE SET token=excluded.token", add.ID, keys.RulesToken()); err != nil {
			return nil, err
		}
		revision := strconv.FormatUint(a.Head.Revision, 10)
		for _, transport := range []colabmodel.LinkTransport{colabmodel.LinkDoor, colabmodel.LinkHosted} {
			chain, err := colabmodel.LinkDeviceChain(add.Seed, key.space, add.ID, revision, a.Head.Hash, transport)
			if err != nil {
				return nil, err
			}
			cert, err := chain.Certificate()
			if err != nil {
				return nil, err
			}
			if err = putDevice(ctx, tx, cert.DeviceID, chain); err != nil {
				return nil, err
			}
		}
		for _, page := range add.Pages {
			list, err := joinWraps(ctx, tx, key, page, "link", add.ID, enc, a.Head.Revision)
			if err != nil {
				return nil, err
			}
			if len(list) > 0 {
				wrapLists = append(wrapLists, list)
			}
		}
	}
	outcome, err := json.Marshal(map[string]any{"statements": statements, "wrapLists": wrapLists})
	if err != nil {
		return nil, err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO owner_operations(id,digest,outcome) VALUES (?,?,?)", operation, digest[:], outcome); err != nil {
		return nil, err
	}
	return outcome, tx.Commit()
}

// revokeLinkIn removes one live link: it cuts its devices' streams on the
// pages it reaches, revokes those devices and the link, and answers the
// writable pages it reached, which the caller rotates.
func (s *Store) revokeLinkIn(ctx context.Context, tx *sql.Tx, key *Keyring, a *colabmodel.Authority, remove string, statements []json.RawMessage) ([]json.RawMessage, []string, error) {
	grant, ok := a.Principal("link", remove)
	if !ok {
		return nil, nil, ErrInvalid
	}
	if grant.Revoked {
		return nil, nil, ErrDenied
	}
	devices, err := linkDevices(ctx, tx, remove)
	if err != nil {
		return nil, nil, err
	}
	var active []string
	cuts := []colabmodel.StatementCut{}
	for _, page := range grant.Pages {
		log, err := readLog(ctx, tx, key, page)
		if err != nil {
			return nil, nil, err
		}
		if !log.Policy.Writable() {
			continue
		}
		active = append(active, page)
		p, err := snapshot(ctx, tx, key, page)
		if err != nil {
			return nil, nil, err
		}
		for _, cut := range p.Cuts {
			if !slices.Contains(devices, cut.StreamID) {
				continue
			}
			if len(cuts) >= 512 {
				return nil, nil, ErrCapacity
			}
			wire, err := cut.Encode()
			if err != nil {
				return nil, nil, err
			}
			cuts = append(cuts, colabmodel.StatementCut{PageID: page, Epoch: strconv.FormatUint(log.Policy.Epoch, 10), Namespace: cut.Namespace, Cut: b64(wire)})
		}
	}
	body, err := json.Marshal(map[string]any{"linkId": remove, "cuts": cuts})
	if err != nil {
		return nil, nil, err
	}
	if statements, err = s.appendOwner(ctx, tx, key, a, "link.remove", body, statements); err != nil {
		return nil, nil, err
	}
	for _, id := range devices {
		if _, err = tx.ExecContext(ctx, `UPDATE devices SET record=CAST(json_set(CAST(record AS TEXT),'$.revoked',json('true')) AS BLOB) WHERE id=?`, id); err != nil {
			return nil, nil, err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE recipients SET record=CAST(json_set(CAST(record AS TEXT),'$.revoked',json('true')) AS BLOB) WHERE kind='link' AND id=?`, remove); err != nil {
		return nil, nil, err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM link_admissions WHERE link=?", remove); err != nil {
		return nil, nil, err
	}
	return statements, active, nil
}

// rotateIn advances each page's epoch in the caller's transaction; rotate
// signs one page's advance and commits it through the callback.
func (s *Store) rotateIn(ctx context.Context, tx *sql.Tx, key *Keyring, pages []string, rotate func(*PageSnapshot, CommitRotation) error, statements []json.RawMessage, wrapLists [][]json.RawMessage) ([]json.RawMessage, [][]json.RawMessage, error) {
	for _, page := range pages {
		p, err := snapshot(ctx, tx, key, page)
		if err != nil {
			return nil, nil, err
		}
		var outcome []byte
		err = rotate(p, func(st *colabmodel.StatementEnvelope, change *EpochChange) ([]byte, error) {
			if outcome != nil || change == nil {
				return nil, ErrInvalid
			}
			data, e := s.applyTransition(ctx, tx, key, p, st, change, nil)
			outcome = data
			return data, e
		})
		if err != nil {
			return nil, nil, err
		}
		var applied struct {
			Statements []json.RawMessage `json:"statements"`
			WrapLists  [][]json.RawMessage
		}
		if outcome == nil || json.Unmarshal(outcome, &applied) != nil {
			return nil, nil, ErrInvalid
		}
		statements = append(statements, applied.Statements...)
		wrapLists = append(wrapLists, applied.WrapLists...)
	}
	return statements, wrapLists, nil
}

// appendOwner signs one space statement on the current head.
func (s *Store) appendOwner(ctx context.Context, tx *sql.Tx, key *Keyring, a *colabmodel.Authority, operation string, body []byte, statements []json.RawMessage) ([]json.RawMessage, error) {
	statement, err := key.SignStatement(&a.Head, operation, body)
	if err != nil {
		return nil, err
	}
	if _, err = appendStatement(ctx, tx, key, &a.Head, statement); err != nil {
		return nil, err
	}
	wire, err := statement.JSON()
	if err != nil {
		return nil, err
	}
	return append(statements, wire), nil
}

// linkDevices lists the stored devices a link certifies.
func linkDevices(ctx context.Context, tx *sql.Tx, link string) ([]string, error) {
	return issuedDevices(ctx, tx, "link", link)
}

// issuedDevices lists the stored devices one principal certifies.
func issuedDevices(ctx context.Context, tx *sql.Tx, kind, issuer string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT id,record FROM devices ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		var record []byte
		if err = rows.Scan(&id, &record); err != nil {
			return nil, err
		}
		var d struct{ Chain []byte }
		if json.Unmarshal(record, &d) != nil {
			return nil, ErrInvalid
		}
		chain, err := colabmodel.ParseCertificateChain(d.Chain)
		if err != nil {
			return nil, err
		}
		cert, err := chain.Certificate()
		if err != nil {
			return nil, err
		}
		if cert.IssuerKind == kind && cert.IssuerID == issuer {
			out = append(out, id)
		}
	}
	return out, rows.Err()
}

func putDevice(ctx context.Context, tx *sql.Tx, id string, chain *colabmodel.CertificateChain) error {
	raw, err := chain.JSON()
	if err != nil {
		return err
	}
	list := make([]int, len(raw))
	for i, b := range raw {
		list[i] = int(b)
	}
	record, err := json.Marshal(map[string]any{"chain": list, "revoked": false})
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "INSERT INTO devices VALUES (?,?)", id, record)
	return err
}

// joinWraps gives a new recipient the page's readable epoch keys: the current
// one, or every retained one when the page shares its history.
func joinWraps(ctx context.Context, tx *sql.Tx, key *Keyring, page, kind, id string, recipient [32]byte, revision uint64) ([]json.RawMessage, error) {
	log, err := readLog(ctx, tx, key, page)
	if err != nil {
		return nil, err
	}
	limit := 64
	if log.Policy.CurrentHistory {
		limit = 1
	}
	rows, err := tx.QueryContext(ctx, "SELECT epoch,secret FROM epoch_secrets WHERE page=? AND epoch<=? ORDER BY epoch DESC LIMIT ?", page, sequence(log.Policy.Epoch), limit)
	if err != nil {
		return nil, err
	}
	type secret struct {
		epoch uint64
		raw   []byte
	}
	var secrets []secret
	for rows.Next() {
		var seq string
		var raw []byte
		if err = rows.Scan(&seq, &raw); err != nil {
			rows.Close()
			return nil, err
		}
		n, err := strconv.ParseUint(seq, 10, 64)
		if err != nil || len(raw) != 32 {
			rows.Close()
			return nil, ErrInvalid
		}
		secrets = append(secrets, secret{n, raw})
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return nil, err
	}
	var list []json.RawMessage
	for i := len(secrets) - 1; i >= 0; i-- {
		h := colabmodel.WrapHeader{Space: key.space, Page: page, Epoch: strconv.FormatUint(secrets[i].epoch, 10), RecipientKind: kind, RecipientID: id, RecipientKey: recipient, SignerKey: key.owner, MembershipRevision: strconv.FormatUint(revision, 10)}
		wrap, err := key.SealWrap(h, [32]byte(secrets[i].raw))
		clear(secrets[i].raw)
		if err != nil {
			return nil, err
		}
		wire, err := wrap.JSON()
		if err != nil {
			return nil, err
		}
		if _, err = tx.ExecContext(ctx, "INSERT INTO wraps VALUES(?,?,?,?,?,?)", page, sequence(secrets[i].epoch), kind, id, sequence(revision), wire); err != nil {
			return nil, err
		}
		list = append(list, wire)
	}
	return list, nil
}
