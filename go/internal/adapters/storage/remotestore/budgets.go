package remotestore

import (
	"context"
	"database/sql"
	"errors"
	"math"

	"github.com/tmt-ninja/tmt/go/internal/remoteprotocol"
)

// Persisted fixed-window budgets per subject and minute. A clock rollback
// never resets a window.
const (
	callBudget     = 120
	sendBudget     = 20
	approvalBudget = 60
	// HeldBudget bounds a hold-mode device's outstanding held sends.
	HeldBudget   = 16
	budgetWindow = 60_000
	budgetKeys   = 100_000
)

type budget struct {
	kind    string
	maximum int64
}

var (
	callCharge     = budget{"call", callBudget}
	sendCharge     = budget{"send", sendBudget}
	approvalCharge = budget{"approval", approvalBudget}
)

func charge(ctx context.Context, tx *sql.Tx, subject string, kind budget, now uint64) error {
	if now > math.MaxInt64 {
		return remoteprotocol.StateUnavailable("time out of range")
	}
	at := int64(now)
	var started, used int64
	err := tx.QueryRowContext(ctx, "SELECT started_ms,used FROM budgets WHERE subject=?1 AND kind=?2",
		subject, kind.kind).Scan(&started, &used)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		var keys int64
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM budgets").Scan(&keys); err != nil {
			return remoteprotocol.StateUnavailable(err)
		}
		if keys >= budgetKeys {
			return remoteprotocol.StateUnavailable("budget capacity")
		}
		started, used = at, 0
	case err != nil:
		return remoteprotocol.StateUnavailable(err)
	case started < 0 || used < 1 || used > kind.maximum:
		return remoteprotocol.StateUnavailable("invalid budget state")
	case saturatingSub(at, started) >= budgetWindow:
		started, used = at, 0
	}
	if used >= kind.maximum {
		return remoteprotocol.NewError("REMOTE_RATE_LIMITED", "Remote minute budget exhausted.")
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO budgets VALUES (?1,?2,?3,?4) ON CONFLICT(subject,kind)
		DO UPDATE SET started_ms=excluded.started_ms,used=excluded.used`, subject, kind.kind, started, used+1); err != nil {
		return remoteprotocol.StateUnavailable(err)
	}
	return nil
}

func saturatingSub(a, b int64) int64 {
	if b < 0 && a > math.MaxInt64+b {
		return math.MaxInt64
	}
	if b > 0 && a < math.MinInt64+b {
		return math.MinInt64
	}
	return a - b
}

// ChargeCall spends one authenticated call from the device's minute budget.
func (s *Store) ChargeCall(ctx context.Context, client string, now uint64) error {
	return s.chargeOne(ctx, client, callCharge, now)
}

// ChargeApproval spends one approval from the recipient's minute budget.
func (s *Store) ChargeApproval(ctx context.Context, recipient string, now uint64) error {
	if !remoteprotocol.CoreID(recipient) {
		return remoteprotocol.StateUnavailable("invalid approval recipient")
	}
	return s.chargeOne(ctx, recipient, approvalCharge, now)
}

func (s *Store) chargeOne(ctx context.Context, subject string, kind budget, now uint64) error {
	tx, cancel, err := s.immediate(ctx)
	if err != nil {
		return err
	}
	defer cancel()
	defer tx.Rollback()
	if err := charge(ctx, tx, subject, kind, now); err != nil {
		return err
	}
	return commit(tx)
}
