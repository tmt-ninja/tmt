package spacestore

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/pagemodel"
)

type progress struct{ fingerprint, content string }

// AnswerKey identifies a message across edits and question rounds.
type AnswerKey struct{ Writer, Message string }

// AnswerForms tracks the first verified form for each answer. Only a serving
// writer supplies additions. A nil form records an absent question at binding.
func (s *Store) AnswerForms(ctx context.Context, key *Keyring, page, revision string, additions map[AnswerKey]*string) (map[AnswerKey]*string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if len(additions) > 0 {
		a, err := readLog(ctx, tx, key, page)
		if err != nil {
			return nil, err
		}
		current, err := listedRevision(ctx, tx, a)
		if err != nil {
			return nil, err
		}
		if revision == "" || current != revision {
			return nil, ErrConflict
		}
		for id, form := range additions {
			if _, err := tx.ExecContext(ctx, "INSERT INTO answer_forms(page,writer,message,form) VALUES (?,?,?,?) ON CONFLICT(page,writer,message) DO NOTHING", page, id.Writer, id.Message, form); err != nil {
				return nil, err
			}
		}
	}
	rows, err := tx.QueryContext(ctx, "SELECT writer,message,form FROM answer_forms WHERE page=?", page)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[AnswerKey]*string{}
	for rows.Next() {
		var id AnswerKey
		var form *string
		if err := rows.Scan(&id.Writer, &id.Message, &form); err != nil {
			return nil, err
		}
		out[id] = form
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}

// notRecordedDeleted leaves out the pages p that the store recorded as deleted.
// It only saves reading them: the signed log decides what a list names.
const notRecordedDeleted = "NOT EXISTS(SELECT 1 FROM page_deletions d WHERE d.page=p.page)"

func pageProgress(ctx context.Context, tx *sql.Tx, head string) (map[string]progress, string, error) {
	rows, err := tx.QueryContext(ctx, `SELECT p.page,p.epoch,
(SELECT count(*) FROM receipts r WHERE r.page=p.page AND r.epoch=p.epoch),
(SELECT count(*) FROM checkpoints c WHERE c.page=p.page AND c.epoch=p.epoch)
FROM pages p WHERE `+notRecordedDeleted+` ORDER BY p.page`)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	values := map[string]progress{}
	var parts [][2]string
	for rows.Next() {
		var page, epoch string
		var receipts, cuts int64
		if err = rows.Scan(&page, &epoch, &receipts, &cuts); err != nil {
			return nil, "", err
		}
		fingerprint := fmt.Sprintf("%s:%s:%d:%d", epoch, head, receipts, cuts)
		values[page] = progress{fingerprint, contentProgress(epoch, receipts, cuts)}
		parts = append(parts, [2]string{page, fingerprint})
	}
	if err = rows.Err(); err != nil {
		return nil, "", err
	}
	token, err := pagemodel.PageListToken(parts)
	return values, token, err
}

func contentProgress(epoch string, receipts, cuts int64) string {
	return fmt.Sprintf("%s:0:%d:%d", epoch, receipts, cuts)
}

// ListedContentRevision returns the content revision the owner list names for
// one page now.
func (s *Store) ListedContentRevision(ctx context.Context, page string) (string, error) {
	var epoch string
	var receipts, cuts int64
	if err := s.db.QueryRowContext(ctx, `SELECT p.epoch,
(SELECT count(*) FROM receipts r WHERE r.page=p.page AND r.epoch=p.epoch),
(SELECT count(*) FROM checkpoints c WHERE c.page=p.page AND c.epoch=p.epoch)
FROM pages p WHERE p.page=?`, page).Scan(&epoch, &receipts, &cuts); err != nil {
		return "", err
	}
	return pagemodel.ContentRevision(page, contentProgress(epoch, receipts, cuts))
}

func (s *Store) ListToken(ctx context.Context) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	return listToken(ctx, tx)
}

func listToken(ctx context.Context, tx *sql.Tx) (string, error) {
	var revision string
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE((SELECT revision FROM owner_state),'0')").Scan(&revision); err != nil {
		return "", err
	}
	n, err := strconv.ParseUint(revision, 10, 64)
	if err != nil {
		return "", err
	}
	_, token, err := pageProgress(ctx, tx, strconv.FormatUint(n, 10))
	return token, err
}

// PageRevision returns a live page's current revision without reading its
// encrypted bodies. It refuses a deleted page as a fold does.
func (s *Store) PageRevision(ctx context.Context, key *Keyring, page string) (string, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	a, err := readLog(ctx, tx, key, page)
	if err != nil {
		return "", err
	}
	if a.Policy.Deleted {
		return "", pagemodel.ErrInvalid
	}
	if err = current(ctx, tx, Stream{Page: page, Epoch: a.Policy.Epoch}); err != nil {
		return "", err
	}
	return currentRevision(ctx, tx, a)
}

// currentRevision requires a to be the page's current authority in tx.
func currentRevision(ctx context.Context, tx *sql.Tx, a *pagemodel.Authority) (string, error) {
	revision, err := listedRevision(ctx, tx, a)
	if err != nil || revision != "" {
		return revision, err
	}
	// A frozen page has no listed revision.
	p, err := loadSnapshot(ctx, tx, a)
	if err != nil {
		return "", err
	}
	return p.Revision, nil
}

// listedRevision takes the same stream cuts as a full page read without
// copying encrypted bodies into the owner list.
func listedRevision(ctx context.Context, tx *sql.Tx, a *pagemodel.Authority) (string, error) {
	cuts, err := listedCuts(ctx, tx, a)
	if err != nil || cuts == nil {
		return "", err
	}
	return a.Revision(cuts)
}

// listedCuts returns nil for a frozen page.
func listedCuts(ctx context.Context, tx *sql.Tx, a *pagemodel.Authority) ([]pagemodel.StreamCut, error) {
	rows, err := tx.QueryContext(ctx, `WITH ns(name) AS (VALUES('content'),('own'))
SELECT s.stream,s.frozen,ns.name,c.seq,c.hash,c.head,r.seq,r.hash
FROM streams s CROSS JOIN ns
LEFT JOIN checkpoints c ON c.page=s.page AND c.epoch=s.epoch AND c.stream=s.stream AND c.namespace=ns.name
AND c.seq=(SELECT MAX(seq) FROM checkpoints WHERE page=s.page AND epoch=s.epoch AND stream=s.stream AND namespace=ns.name)
LEFT JOIN receipts r ON r.page=s.page AND r.epoch=s.epoch AND r.stream=s.stream AND r.namespace=ns.name
AND r.seq=(SELECT MAX(seq) FROM receipts WHERE page=s.page AND epoch=s.epoch AND stream=s.stream AND namespace=ns.name)
WHERE s.page=? AND s.epoch=? LIMIT 513`, a.Page, strconv.FormatUint(a.Policy.Epoch, 10))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	p := PageSnapshot{Streams: map[string]*PageStream{}}
	for rows.Next() {
		var id string
		var ns Namespace
		var frozen bool
		var cp, tail *string
		var checkpoint, head, hash []byte
		if err = rows.Scan(&id, &frozen, &ns, &cp, &checkpoint, &head, &tail, &hash); err != nil {
			return nil, err
		}
		if frozen {
			return nil, nil
		}
		st := p.Streams[id]
		if st == nil {
			if len(p.Streams) >= 256 {
				return nil, ErrCapacity
			}
			st = &PageStream{Checkpoints: map[Namespace]Envelope{}}
			p.Streams[id] = st
		}
		if cp != nil {
			n, e := strconv.ParseUint(*cp, 10, 64)
			if e != nil || len(checkpoint) != 32 || len(head) != 32 {
				return nil, ErrInvalid
			}
			st.Checkpoints[ns] = Envelope{Sequence: n, Hash: [32]byte(checkpoint), Previous: [32]byte(head)}
		}
		if tail != nil {
			n, e := strconv.ParseUint(*tail, 10, 64)
			if e != nil || len(hash) != 32 {
				return nil, ErrInvalid
			}
			st.Updates = append(st.Updates, Envelope{Namespace: ns, Sequence: n, Hash: [32]byte(hash)})
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	cuts := p.streamCuts()
	if cuts == nil {
		cuts = []pagemodel.StreamCut{}
	}
	return cuts, nil
}
