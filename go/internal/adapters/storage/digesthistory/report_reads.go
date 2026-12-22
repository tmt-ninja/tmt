package digesthistory

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

type TimedSettlement struct {
	Identity string
	Event    Settlement
}

type Coverage struct {
	Started uint64
	Through uint64
	RawFrom uint64
	Gap     *string
}

func (s *Store) Settlements(ctx context.Context, from, through uint64) ([]TimedSettlement, error) {
	if from > through || !core.ValidJSSafeInteger(through) {
		return nil, invalid("Invalid settlement window")
	}
	rows, err := s.db.QueryContext(ctx, "SELECT identity_id,inputs FROM events WHERE settled>? AND settled<=? ORDER BY identity_id,settled,sequence", from, through)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var results []TimedSettlement
	for rows.Next() {
		var row TimedSettlement
		var input []byte
		if err := rows.Scan(&row.Identity, &input); err != nil {
			return nil, err
		}
		row.Event, err = parseSettlement(input)
		if err != nil {
			return nil, invalid("Invalid stored settlement")
		}
		results = append(results, row)
	}
	return results, rows.Err()
}

// Since is the oldest retained evidence, or nil for an empty store. Eviction is
// oldest first, so a window that starts before it is only partly covered. A
// reader never upgrades a store, and an older one may lack either table.
func (s *Store) Since(ctx context.Context) (*uint64, error) {
	var oldest *uint64
	for _, table := range [][2]string{{"decisions", "at_ms"}, {"events", "collected"}} {
		var present bool
		if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=?)", table[0]).Scan(&present); err != nil {
			return nil, err
		}
		if !present {
			continue
		}
		var at *uint64
		if err := s.db.QueryRowContext(ctx, "SELECT MIN("+table[1]+") FROM "+table[0]).Scan(&at); err != nil {
			return nil, err
		}
		if at != nil && (oldest == nil || *at < *oldest) {
			oldest = at
		}
	}
	return oldest, nil
}

func (s *Store) Coverage(ctx context.Context, from, through uint64) (map[string]Coverage, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,started,through,raw_from,
		(SELECT reason FROM gaps WHERE identity_id=members.id AND from_ms<=?2 AND through_ms>=?1 LIMIT 1)
		FROM members`, from, through)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	results := make(map[string]Coverage)
	for rows.Next() {
		var id string
		var row Coverage
		if err := rows.Scan(&id, &row.Started, &row.Through, &row.RawFrom, &row.Gap); err != nil {
			return nil, err
		}
		if !validNumbers(&row.Started, &row.Through, &row.RawFrom) {
			return nil, invalid("Unsafe history watermark")
		}
		results[id] = row
	}
	return results, rows.Err()
}
