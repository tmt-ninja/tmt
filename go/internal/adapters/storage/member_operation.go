package storage

import (
	"context"

	"github.com/tmt-ninja/tmt/go/internal/core"
	"github.com/tmt-ninja/tmt/go/internal/home"
)

// HasWaitingMemberOperation is the read-only shortcut of a turn end: whether
// any member's operation waits for one, or is a move that a worker which ended
// may have left halfway. Almost no turn end has to open the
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
			waiting = waiting || operation != nil && (operation.State == core.OperationWaiting || operation.State == core.OperationStarting && operation.Moves())
		}
		return err
	})
	return err == nil && waiting
}

// MemberHeadless is whether the member's agent ran headless last. An error is
// no answer: nothing may be started on it.
func MemberHeadless(ctx context.Context, root home.Root, id core.IdentityID) (bool, error) {
	var marks []string
	err := withCurrentReadOnlyDatabase(ctx, root, "headless members", callerContextWaitMs, func(r records) error {
		var err error
		marks, err = scanRows(r, `SELECT value FROM identity_metadata WHERE identity_id=? AND key=?`, func(row scanner) (string, error) {
			var mark string
			err := row.Scan(&mark)
			return mark, err
		}, string(id), core.MemberHeadlessKey)
		return err
	})
	return len(marks) != 0, err
}
