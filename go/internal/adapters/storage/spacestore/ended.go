package colabstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// Ending a device or a link is one short write that every check here reads. Two
// things follow it, in transactions of their own: the signed statement, and a
// new key for each page whose key the device or link was given. A page takes no
// write before its new key. See "Ending access" in colab-v1.md.

// ErrKeyDue refuses a write to a page that has to change its key first.
var ErrKeyDue = fmt.Errorf("%w: the page changes its key before the next write", ErrStaleEpoch)

// Ended names a device or a link whose access ended here.
type Ended struct{ Kind, ID string }

const endedSQL = `SELECT 'link',id FROM recipients WHERE kind='link' AND json_extract(CAST(record AS TEXT),'$.revoked')
 UNION ALL SELECT 'device',device_id FROM device_registrations WHERE revoked=1`

func ended(ctx context.Context, tx *sql.Tx) ([]Ended, error) {
	rows, err := tx.QueryContext(ctx, endedSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Ended
	for rows.Next() {
		var e Ended
		if err = rows.Scan(&e.Kind, &e.ID); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// endDevice and endLink are the write that ends access.
func endDevice(ctx context.Context, tx *sql.Tx, id string) error {
	_, err := tx.ExecContext(ctx, `UPDATE devices SET record=CAST(json_set(CAST(record AS TEXT),'$.revoked',json('true')) AS BLOB) WHERE id=?`, id)
	return err
}

func endLink(ctx context.Context, tx *sql.Tx, id string) error {
	devices, err := linkDevices(ctx, tx, id)
	if err != nil {
		return err
	}
	for _, device := range devices {
		if err = endDevice(ctx, tx, device); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE recipients SET record=CAST(json_set(CAST(record AS TEXT),'$.revoked',json('true')) AS BLOB) WHERE kind='link' AND id=?`, id); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM link_admissions WHERE link=?", id)
	return err
}

// keyDue reports whether the page's current key was given to a device or link
// that has ended. wraps records every key that was given, so nothing else has
// to be kept, and a page that was archived meanwhile is still found.
func keyDue(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, page string) (due bool, err error) {
	err = q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pages p JOIN wraps w ON w.page=p.page AND w.epoch=printf('%020d',p.epoch)
 WHERE p.page=? AND CASE w.kind
 WHEN 'device' THEN EXISTS(SELECT 1 FROM device_registrations r WHERE r.device_id=w.recipient AND r.revoked=1)
  OR EXISTS(SELECT 1 FROM devices d WHERE d.id=w.recipient AND json_extract(CAST(d.record AS TEXT),'$.revoked'))
 WHEN 'link' THEN EXISTS(SELECT 1 FROM recipients l WHERE l.kind='link' AND l.id=w.recipient AND json_extract(CAST(l.record AS TEXT),'$.revoked')) END)`, page).Scan(&due)
	return due, err
}

// refuseDue belongs in every transaction that stores something sealed with the
// page's key.
func refuseDue(ctx context.Context, tx *sql.Tx, page string) error {
	due, err := keyDue(ctx, tx, page)
	if err == nil && due {
		err = ErrKeyDue
	}
	return err
}

// KeyDue reports whether the page changes its key before the next write.
func (s *Store) KeyDue(ctx context.Context, page string) (bool, error) {
	return keyDue(ctx, s.db, page)
}

// ChangeDueKey gives the page its new key if one is due, and reports whether it
// did. A page that nobody may write keeps the old one until somebody may.
func (s *Store) ChangeDueKey(ctx context.Context, key *Keyring, page string, rotate func(*PageSnapshot, CommitRotation) error) (bool, error) {
	if due, err := s.KeyDue(ctx, page); err != nil || !due {
		return false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	if due, err := keyDue(ctx, tx, page); err != nil || !due {
		return false, err
	}
	a, err := readLog(ctx, tx, key, page)
	if err != nil || !a.Policy.Writable() {
		return false, err
	}
	if _, _, err = s.rotateIn(ctx, tx, key, []string{page}, rotate, nil, nil); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// Unsigned lists what ended here and is not in the signed log yet. It is read
// from the state alone, so nothing is forgotten when a serve stops.
func (s *Store) Unsigned(ctx context.Context, key *Keyring) ([]Ended, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	list, err := ended(ctx, tx)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	a, err := signedLog(ctx, tx, key)
	if err != nil {
		return nil, err
	}
	var out []Ended
	for _, e := range list {
		signed, err := isSigned(ctx, tx, a, e)
		if err != nil {
			return nil, err
		}
		if !signed {
			out = append(out, e)
		}
	}
	return out, nil
}

// signedLog is the space's authority without what only this store knows.
func signedLog(ctx context.Context, tx *sql.Tx, key *Keyring) (*colabmodel.Authority, error) {
	log, err := readMembership(ctx, tx, key)
	if err != nil {
		return nil, err
	}
	return log.Fold(colabmodel.SpaceScopePage)
}

// isSigned also answers true when there is nothing to sign: a device that never
// registered is not in the log.
func isSigned(ctx context.Context, tx *sql.Tx, a *colabmodel.Authority, e Ended) (bool, error) {
	if e.Kind == "link" {
		grant, ok := a.Principal("link", e.ID)
		return !ok || grant.Revoked, nil
	}
	if a.RevokedDevice(e.ID) {
		return true, nil
	}
	var known bool
	err := tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM devices WHERE id=?)", e.ID).Scan(&known)
	return !known, err
}

// StatementCuts bounds a removal's signed statement: it holds at most this many cuts, and as many folds.
const StatementCuts = 512

// PageCuts counts what one page adds to the statement.
type PageCuts struct {
	Page string
	Cuts int
}

// SignEnd signs the statement of one removal. When it does not fit, nothing
// changes, the error is ErrCapacity and over lists the pages it would name: a
// key change takes a page off that list.
func (s *Store) SignEnd(ctx context.Context, key *Keyring, e Ended) (over []PageCuts, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	_, over, err = s.signEnd(ctx, tx, key, e, nil)
	if err != nil {
		return over, err
	}
	return nil, tx.Commit()
}

func (s *Store) signEnd(ctx context.Context, tx *sql.Tx, key *Keyring, e Ended, statements []json.RawMessage) ([]json.RawMessage, []PageCuts, error) {
	log, err := readMembership(ctx, tx, key)
	if err != nil {
		return nil, nil, err
	}
	a, err := log.Fold(colabmodel.SpaceScopePage)
	if err != nil {
		return nil, nil, err
	}
	if signed, err := isSigned(ctx, tx, a, e); err != nil || signed {
		return statements, nil, err
	}
	devices, operation, body := []string{e.ID}, "device.revoke", map[string]any{"deviceId": e.ID}
	if e.Kind == "link" {
		operation, body = "link.remove", map[string]any{"linkId": e.ID}
		if devices, err = linkDevices(ctx, tx, e.ID); err != nil {
			return nil, nil, err
		}
	}
	cuts, pages, err := endCuts(ctx, tx, log, devices)
	if err != nil {
		return nil, nil, err
	}
	if len(cuts) > StatementCuts {
		return nil, pages, ErrCapacity
	}
	body["cuts"] = cuts
	if e.Kind == "device" {
		folds, err := signedFolds(ctx, tx, e.ID)
		if err != nil {
			return nil, nil, err
		}
		if len(folds) > 0 {
			body["folds"] = folds
		}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, nil, err
	}
	statements, err = s.appendOwner(ctx, tx, key, a, operation, raw, statements)
	return statements, nil, err
}

// endCuts says how far these devices wrote on every page, archived ones too:
// without its cut, what they wrote there could not be read any more.
func endCuts(ctx context.Context, tx *sql.Tx, log *colabmodel.VerifiedLog, devices []string) ([]colabmodel.StatementCut, []PageCuts, error) {
	written := map[string][]string{}
	for _, id := range devices {
		pages, err := catalogNames(ctx, tx, "SELECT s.page FROM streams s JOIN pages p ON p.page=s.page AND p.epoch=s.epoch WHERE s.stream=?", id)
		if err != nil {
			return nil, nil, err
		}
		for _, page := range pages {
			written[page] = append(written[page], id)
		}
	}
	cuts, counts := []colabmodel.StatementCut{}, []PageCuts{}
	for page, ids := range sortedPages(written) {
		a, err := log.Fold(page)
		if err != nil {
			return nil, nil, err
		}
		if a.Policy.Deleted {
			continue
		}
		epoch := a.Policy.Epoch
		p := PageSnapshot{Streams: map[string]*PageStream{}}
		for _, id := range ids {
			st := &PageStream{Checkpoints: map[Namespace]Envelope{}, Anchors: map[uint64]Envelope{}}
			if err = st.load(ctx, tx, Stream{Page: page, Epoch: epoch, ID: id}); err != nil {
				return nil, nil, err
			}
			p.Streams[id] = st
		}
		list := p.streamCuts()
		for _, cut := range list {
			raw, err := cut.Encode()
			if err != nil {
				return nil, nil, err
			}
			cuts = append(cuts, colabmodel.StatementCut{PageID: page, Epoch: strconv.FormatUint(epoch, 10), Namespace: cut.Namespace, Cut: b64(raw)})
		}
		counts = append(counts, PageCuts{page, len(list)})
	}
	return cuts, counts, nil
}

func sortedPages(m map[string][]string) func(func(string, []string) bool) {
	pages := make([]string, 0, len(m))
	for page := range m {
		pages = append(pages, page)
	}
	slices.Sort(pages)
	return func(yield func(string, []string) bool) {
		for _, page := range pages {
			if !yield(page, m[page]) {
				return
			}
		}
	}
}

// signedFolds lists the checkpoints this device made of other devices' streams.
// History keeps them, so a key change does not make them fewer.
func signedFolds(ctx context.Context, tx *sql.Tx, id string) ([]string, error) {
	rows, err := tx.QueryContext(ctx, "SELECT hash FROM checkpoints WHERE signer=? AND payload IS NOT NULL ORDER BY hash LIMIT ?", id, StatementCuts+1)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var folds []string
	for rows.Next() {
		var hash []byte
		if err = rows.Scan(&hash); err != nil {
			return nil, err
		}
		if len(hash) != 32 {
			return nil, ErrInvalid
		}
		if len(folds) >= StatementCuts {
			return nil, ErrCapacity
		}
		folds = append(folds, b64(hash))
	}
	return folds, rows.Err()
}
