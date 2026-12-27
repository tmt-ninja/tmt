package colabstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// EditDecisionLimit bounds one page epoch's settled edit requests, as Rust's
// EDIT_DECISIONS does.
const EditDecisionLimit = 1024

// EditDecisions are the (writer, operation) pairs already decided in the
// page's epoch.
func (s *Store) EditDecisions(ctx context.Context, page string, epoch uint64) (map[[2]string]bool, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT writer,operation FROM edit_decisions WHERE page=? AND epoch=?", page, strconv.FormatUint(epoch, 10))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[[2]string]bool{}
	for rows.Next() {
		var writer, operation string
		if err = rows.Scan(&writer, &operation); err != nil {
			return nil, err
		}
		out[[2]string{writer, operation}] = true
	}
	return out, rows.Err()
}

// DecideEdit records one request's decision (applied, conflict or refused).
// The first decision stands; earlier epochs' decisions are dropped.
func (s *Store) DecideEdit(ctx context.Context, page string, epoch uint64, writer, operation, state string) error {
	if !colabmodel.ValidGeneratedID(writer) || !colabmodel.ValidGeneratedID(operation) || state != "applied" && state != "conflict" && state != "refused" {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	e := strconv.FormatUint(epoch, 10)
	if _, err = tx.ExecContext(ctx, "DELETE FROM edit_decisions WHERE page=? AND epoch<>?", page, e); err != nil {
		return err
	}
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM edit_decisions WHERE page=? AND epoch=?", page, e).Scan(&count); err != nil {
		return err
	}
	if count >= EditDecisionLimit {
		return ErrCapacity
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO edit_decisions(page,epoch,writer,operation,state) VALUES (?,?,?,?,?)", page, e, writer, operation, state); err != nil {
		return err
	}
	return tx.Commit()
}

// EditResult is the terminal result recorded for one metadata request, or
// nil; recovery republishes it rather than deciding the request again.
func (s *Store) EditResult(ctx context.Context, page string, epoch uint64, writer, operation string) ([]byte, error) {
	var result sql.NullString
	err := s.db.QueryRowContext(ctx, "SELECT result FROM edit_decisions WHERE page=? AND epoch=? AND writer=? AND operation=?", page, strconv.FormatUint(epoch, 10), writer, operation).Scan(&result)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !result.Valid {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return []byte(result.String), nil
}

// DecideMetadata records a metadata request's decision with its terminal
// result before the result is published. The first result wins.
func (s *Store) DecideMetadata(ctx context.Context, page string, epoch uint64, writer, operation, state string, result []byte) error {
	if !colabmodel.ValidGeneratedID(writer) || !colabmodel.ValidGeneratedID(operation) || state != "applied" && state != "conflict" && state != "refused" || !json.Valid(result) {
		return ErrInvalid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	e := strconv.FormatUint(epoch, 10)
	if _, err = tx.ExecContext(ctx, "DELETE FROM edit_decisions WHERE page=? AND epoch<>?", page, e); err != nil {
		return err
	}
	var count int
	if err = tx.QueryRowContext(ctx, "SELECT count(*) FROM edit_decisions WHERE page=? AND epoch=?", page, e).Scan(&count); err != nil {
		return err
	}
	if count >= EditDecisionLimit {
		return ErrCapacity
	}
	if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO edit_decisions(page,epoch,writer,operation,state,result) VALUES (?,?,?,?,?,?)", page, e, writer, operation, state, string(result)); err != nil {
		return err
	}
	return tx.Commit()
}
