package storage

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// HasWaitingMemberOperation is the read-only shortcut of a turn end: whether
// any member's operation waits for one. Almost no turn end has to open the
// store for it.
func HasWaitingMemberOperation(ctx context.Context, root home.Root) bool {
	waiting := false
	err := withCurrentReadOnlyDatabase(ctx, root, "member operations", callerContextWaitMs, func(r records) error {
		documents, err := scanRows(r, `SELECT m.value FROM identity_metadata m JOIN identities i ON i.id=m.identity_id
			WHERE i.retired_at_ms IS NULL AND m.key=?`, func(row scanner) (string, error) {
			var document string
			err := row.Scan(&document)
			return document, err
		}, core.MemberOperationKey)
		for _, document := range documents {
			operation := core.ReadMemberOperation(document)
			waiting = waiting || operation != nil && operation.State == core.OperationWaiting
		}
		return err
	})
	return err == nil && waiting
}
