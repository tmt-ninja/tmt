package spacestore

import (
	"context"
	"database/sql"
	"errors"
)

// topicPagesSQL names the pages that hold what a topic had (#9479), so that a
// list can leave them out without opening them. What a page says of itself,
// meta.topicOf, is what counts. Other builds can ignore the table.
const topicPagesSQL = "CREATE TABLE IF NOT EXISTS topic_pages(page TEXT PRIMARY KEY) WITHOUT ROWID"

// NoteTopicPage is called before the page is made, so none is listed meanwhile.
func (s *Store) NoteTopicPage(ctx context.Context, page string) error {
	_, err := s.db.ExecContext(ctx, "INSERT OR IGNORE INTO topic_pages(page) VALUES (?)", page)
	return err
}

// TopicPage reports whether a page is a topic's own.
func (s *Store) TopicPage(ctx context.Context, page string) (bool, error) {
	return topicPage(ctx, s.db, page)
}

type rowQuerier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func topicPage(ctx context.Context, q rowQuerier, page string) (bool, error) {
	there, err := hasTopicPages(ctx, q)
	if err != nil || !there {
		return false, err
	}
	err = q.QueryRowContext(ctx, "SELECT 1 FROM topic_pages WHERE page=?", page).Scan(new(int))
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// hasTopicPages is false in a space that only an earlier build has opened.
func hasTopicPages(ctx context.Context, q rowQuerier) (there bool, err error) {
	err = q.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name='topic_pages')").Scan(&there)
	return there, err
}

func topicPages(ctx context.Context, tx *sql.Tx) (map[string]bool, error) {
	all := map[string]bool{}
	there, err := hasTopicPages(ctx, tx)
	if err != nil || !there {
		return all, err
	}
	names, err := catalogNames(ctx, tx, "SELECT page FROM topic_pages")
	for _, name := range names {
		all[name] = true
	}
	return all, err
}

// PageDeleted reports whether the space had this page and deleted it.
func (s *Store) PageDeleted(ctx context.Context, key *Keyring, page string) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	log, err := readMembership(ctx, tx, key)
	if err != nil {
		return false, err
	}
	a, err := log.Fold(page)
	return err == nil && a.Policy.Deleted, err
}
