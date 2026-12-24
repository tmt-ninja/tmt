package colabstore

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/schemacopy"
	"github.com/tmt-ninja/tmt/go/internal/colabmodel"
)

// migrate makes schema and data changes in one writer reservation. A reader
// can delay commit without undoing the already published pre-migration copy.
func migrate(ctx context.Context, db *sql.DB, path string) error {
	steps, err := schemaSteps()
	if err != nil {
		return err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	start, err := checkVersion(ctx, tx, path)
	if err != nil {
		return err
	}
	if start == SchemaVersion {
		// No writes: do not require an exclusive lock just to close this check.
		return tx.Rollback()
	}
	_, shared, err := formatNumber(ctx, tx)
	if err != nil {
		return err
	}
	if start != 0 {
		if err := schemacopy.Take(ctx, path, start); err != nil {
			return &BackupError{Err: err}
		}
	}
	for i, step := range steps[start:] {
		version := int(start) + i + 1
		if _, err := tx.ExecContext(ctx, step); err != nil {
			return fmt.Errorf("Colab schema %d: %w", version, err)
		}
		switch version {
		case 22:
			if err := convertObjectsV2(ctx, tx); err != nil {
				return err
			}
		case 23:
			if err := backfillWorkNumbers(ctx, tx); err != nil {
				return err
			}
		}
		if err := setFormat(ctx, tx, uint32(version), shared); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if start != 0 {
		schemacopy.Tidy(path, start)
	}
	return nil
}

// convertObjectsV2 leaves malformed or misnamed originals untouched so the
// corresponding page continues to refuse them. Valid conversions preserve the
// signature, ciphertext and canonical hash. The digest is that of the new bytes;
// the last Rust releases left the old one, see intact.
func convertObjectsV2(ctx context.Context, tx *sql.Tx) error {
	for _, column := range []struct{ table, payload, hash string }{
		{"receipts", "payload", "hash"},
		{"checkpoints", "payload", "hash"},
		{"baselines", "envelope", "NULL"},
	} {
		selectSQL := fmt.Sprintf("SELECT rowid,%s,%s FROM %s WHERE %s IS NOT NULL AND substr(%s,1,1)=X'7B'",
			column.payload, column.hash, column.table, column.payload, column.payload)
		rows, err := tx.QueryContext(ctx, selectSQL)
		if err != nil {
			return err
		}
		type replacement struct {
			row int64
			raw []byte
		}
		var replacements []replacement
		for rows.Next() {
			var row int64
			var raw, named []byte
			if err := rows.Scan(&row, &raw, &named); err != nil {
				rows.Close()
				return err
			}
			envelope, err := colabmodel.ParseObjectJSON(raw)
			if err != nil {
				continue
			}
			hash, err := envelope.Hash()
			if err != nil {
				rows.Close()
				return err
			}
			if named != nil && !bytes.Equal(named, hash[:]) {
				continue
			}
			replacements = append(replacements, replacement{row, envelope.Bytes()})
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, value := range replacements {
			set, args := column.payload+"=?", []any{value.raw, value.row}
			if column.hash != "NULL" {
				set, args = set+",digest=?", []any{value.raw, digestOf(value.raw), value.row}
			}
			if _, err := tx.ExecContext(ctx, fmt.Sprintf("UPDATE %s SET %s WHERE rowid=?", column.table, set), args...); err != nil {
				return err
			}
		}
	}
	return nil
}
