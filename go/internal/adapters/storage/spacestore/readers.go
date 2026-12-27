package colabstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// AdmitReader checks a reader against the live owner log: a public reader
// needs a public page; a link reader needs a live link that lists the page,
// a link or public page and an unrevoked device. It returns the current epoch
// and, for a link reader, the link ID.
func (s *Store) AdmitReader(ctx context.Context, key *Keyring, page string, chain *colabmodel.CertificateChain, now uint64) (uint64, string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, "", err
	}
	defer tx.Rollback()
	a, link, err := admitReader(ctx, tx, key, page, chain, now)
	if err != nil {
		return 0, "", err
	}
	return a.Policy.Epoch, link, nil
}

func admitReader(ctx context.Context, tx *sql.Tx, key *Keyring, page string, chain *colabmodel.CertificateChain, now uint64) (*colabmodel.Authority, string, error) {
	a, err := readLog(ctx, tx, key, page)
	if err != nil {
		return nil, "", err
	}
	if a.Policy.Deleted {
		return nil, "", ErrDenied
	}
	if chain == nil {
		if !a.Policy.Public {
			return nil, "", ErrDenied
		}
		return a, "", nil
	}
	cert, _, err := a.LinkReader(chain, now)
	if err != nil {
		return nil, "", ErrDenied
	}
	var record []byte
	err = tx.QueryRowContext(ctx, "SELECT record FROM devices WHERE id=?", cert.DeviceID).Scan(&record)
	if err == nil {
		var d struct{ Revoked bool }
		if json.Unmarshal(record, &d) != nil || d.Revoked {
			return nil, "", ErrDenied
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, "", err
	}
	var revoked bool
	err = tx.QueryRowContext(ctx, "SELECT revoked FROM device_registrations WHERE device_id=?", cert.DeviceID).Scan(&revoked)
	if err == nil && revoked {
		return nil, "", ErrDenied
	} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, "", err
	}
	return a, cert.IssuerID, nil
}

// BootstrapReader is a reader's catch-up: the log, the page's current streams
// and, for a link reader, the link's epoch keys. A public reader takes its
// keys from the signed share statement.
func (s *Store) BootstrapReader(ctx context.Context, key *Keyring, page string, chain *colabmodel.CertificateChain, now, epoch, after uint64) (*Bootstrap, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	a, link, err := admitReader(ctx, tx, key, page, chain, now)
	if err != nil {
		return nil, err
	}
	if a.Policy.Epoch != epoch {
		return nil, ErrStaleEpoch
	}
	if err = current(ctx, tx, Stream{Page: page, Epoch: epoch}); err != nil {
		return nil, err
	}
	var target wrapTarget
	if link != "" {
		p, _ := a.Principal("link", link)
		target = wrapTarget{kind: "link", id: link, key: p.Enc}
	}
	result, err := bootstrapPage(ctx, tx, key, a, page, epoch, after, target)
	if err != nil {
		return nil, err
	}
	return result, tx.Commit()
}

// KnownDevice reports a stored device or registration with this ID.
func (s *Store) KnownDevice(ctx context.Context, id string) (bool, error) {
	var known bool
	err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM devices WHERE id=?) OR EXISTS(SELECT 1 FROM device_registrations WHERE device_id=?)", id, id).Scan(&known)
	return known, err
}
