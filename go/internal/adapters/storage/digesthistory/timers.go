package digesthistory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Optional extension of the frozen v3 catalog. Older readers ignore it.
const timerSchema = `
CREATE TABLE IF NOT EXISTS timer_runs(
 seat TEXT NOT NULL, rule TEXT NOT NULL, minute INTEGER NOT NULL,
 result TEXT NOT NULL, UNIQUE(seat,rule,minute));
CREATE INDEX IF NOT EXISTS timer_age ON timer_runs(minute);`

// RunTimer commits a conservative result first. A crash anywhere before
// settlement leaves that result intact, even if delivery may have started.
func (s *Store) RunTimer(ctx context.Context, seat, team string, minute uint64, result core.TimerResult, run func() (core.TimerResult, error)) error {
	key := team + "/" + result.RuleID
	result.Reason = "interrupted"
	result.Sent = false
	claim, err := json.Marshal(result)
	if err != nil {
		return err
	}
	var inserted int64
	err = s.write(ctx, func(c *sql.Conn) error {
		row, err := c.ExecContext(ctx, "INSERT INTO timer_runs VALUES(?,?,?,?) ON CONFLICT(seat,rule,minute) DO NOTHING", seat, key, minute, string(claim))
		if err != nil {
			return err
		}
		inserted, err = row.RowsAffected()
		return err
	})
	if err != nil || inserted == 0 {
		return err
	}
	outcome, runErr := run()
	data, err := json.Marshal(outcome)
	if err != nil {
		return errors.Join(runErr, err)
	}
	return errors.Join(runErr, s.write(ctx, func(c *sql.Conn) error {
		row, err := c.ExecContext(ctx, "UPDATE timer_runs SET result=? WHERE seat=? AND rule=? AND minute=?", string(data), seat, key, minute)
		if err != nil {
			return err
		}
		n, err := row.RowsAffected()
		if err == nil && n != 1 {
			return invalid("Timer claim disappeared")
		}
		return err
	}))
}
