package storage

import (
	"context"
	"fmt"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/ports"
)

var _ ports.UsageChangesReader = (*Storage)(nil)

const maxUsageChanges = 32

// ReadUsageChanges mirrors native storage/usage_changes.rs using committed
// usage stamps. The cursor, floor and ordered matches share a deferred snapshot.
func (s *Storage) ReadUsageChanges(ctx context.Context, since uint64) (core.UsageChangesPage, error) {
	page := core.UsageChangesPage{IdentityIDs: []core.IdentityID{}}
	err := s.transact(ctx, true, func(r records) error {
		var usage, floor int64
		if err := r.one(usageCursorSQL).Scan(&usage); err != nil {
			return fmt.Errorf("read usage cursor: %w", err)
		}
		if err := r.one("SELECT value FROM usage_floor WHERE id=1").Scan(&floor); err != nil {
			return fmt.Errorf("read usage floor: %w", err)
		}
		page.Usage = uint64(max(usage, 0))
		if since > page.Usage || since < uint64(max(floor, 0)) {
			page.Reset = true
			return nil
		}
		ids, err := scanRows(r, `SELECT c.identity_id FROM usage_changes c JOIN identities i ON i.id=c.identity_id
			WHERE i.retired_at_ms IS NULL AND c.usage_seq>?
			ORDER BY c.usage_seq,c.identity_id LIMIT ?`,
			func(row scanner) (core.IdentityID, error) {
				var id core.IdentityID
				err := row.Scan(&id)
				return id, err
			}, since, maxUsageChanges+1)
		if err != nil {
			return err
		}
		page.Reset = len(ids) > maxUsageChanges
		if !page.Reset {
			page.IdentityIDs = ids
		}
		return nil
	})
	if err != nil {
		return core.UsageChangesPage{}, err
	}
	return page, nil
}
