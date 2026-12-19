package digesthistory

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
)

// Optional v3 tables. The private retry key is generated lazily. Neither
// the key nor the keyed row identifier is part of a report.
const pollingSchema = `
CREATE TABLE IF NOT EXISTS polling_key(id INTEGER PRIMARY KEY CHECK(id=1), secret BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS polling_events(
 rule TEXT NOT NULL, matcher TEXT NOT NULL, seat TEXT NOT NULL,
 driver TEXT NOT NULL, decision TEXT NOT NULL, at_ms INTEGER NOT NULL);
CREATE INDEX IF NOT EXISTS polling_age ON polling_events(at_ms);
CREATE INDEX IF NOT EXISTS polling_rule ON polling_events(rule,seat);`

// RecordPolling runs only after the managed hook has proved its caller.
// Never wait for the history writer or accept a shell payload here.
func RecordPolling(ctx context.Context, root string, rules []string, seat, driver, event string, now uint64) error {
	if driver != "claude" && driver != "codex" || event == "" {
		return invalid("Invalid polling observation")
	}
	s, err := openHistory(ctx, root, true, 0)
	if err != nil {
		return err
	}
	defer s.Close()
	return s.write(ctx, func(c *sql.Conn) error {
		var key []byte
		err := c.QueryRowContext(ctx, "SELECT secret FROM polling_key WHERE id=1").Scan(&key)
		if errors.Is(err, sql.ErrNoRows) {
			key = make([]byte, 32)
			rand.Read(key)
			_, err = c.ExecContext(ctx, "INSERT INTO polling_key VALUES(1,?)", key)
		}
		if err != nil {
			return err
		}
		if len(key) != 32 {
			return invalid("Invalid polling key")
		}
		for _, rule := range rules {
			mac := hmac.New(sha256.New, key)
			mac.Write([]byte(rule + "\x00" + seat + "\x00" + driver + "\x00" + event))
			id := int64(binary.BigEndian.Uint64(mac.Sum(nil)))
			if _, err := c.ExecContext(ctx, `INSERT INTO polling_events(rowid,rule,matcher,seat,driver,decision,at_ms)
 VALUES(?,?,'polling',?,?,'would_block',?) ON CONFLICT(rowid) DO NOTHING`, id, rule, seat, driver, now); err != nil {
				return err
			}
		}
		return nil
	})
}

func PollingCount(ctx context.Context, root, rule, seat string) (int64, error) {
	s, err := Open(ctx, root, false)
	if err != nil || s == nil {
		return 0, err
	}
	defer s.Close()
	var n int64
	if err := s.db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name='polling_events'").Scan(&n); err != nil || n == 0 {
		return 0, err
	}
	err = s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM polling_events WHERE rule=?1 AND (?2='' OR seat=?2)", rule, seat).Scan(&n)
	return n, err
}
