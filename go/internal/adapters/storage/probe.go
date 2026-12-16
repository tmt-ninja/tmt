//go:build storageprobe

package storage

import (
	"context"
	"errors"
)

type ProbeHealth struct {
	Path          string `json:"path"`
	Open          bool   `json:"open"`
	SchemaVersion int    `json:"schemaVersion"`
	JournalMode   string `json:"journalMode"`
	ForeignKeys   bool   `json:"foreignKeys"`
	BusyTimeoutMs int    `json:"busyTimeoutMs"`
	Synchronous   string `json:"synchronous"`
	FTS5          bool   `json:"fts5"`
}

// ObserveProbe checks the connection admitted by Open and runs a passive checkpoint.
func (s *Storage) ObserveProbe(ctx context.Context) (ProbeHealth, error) {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return ProbeHealth{}, err
	}
	defer conn.Close()

	health := ProbeHealth{Path: s.path}
	var synchronous int
	err = conn.QueryRowContext(ctx, `SELECT
		(SELECT foreign_keys FROM pragma_foreign_keys),
		(SELECT journal_mode FROM pragma_journal_mode),
		(SELECT timeout FROM pragma_busy_timeout),
		(SELECT synchronous FROM pragma_synchronous)`).
		Scan(&health.ForeignKeys, &health.JournalMode, &health.BusyTimeoutMs, &synchronous)
	if err != nil {
		return ProbeHealth{}, err
	}
	if !health.ForeignKeys || health.JournalMode != "wal" || health.BusyTimeoutMs != int(busyTimeout.Milliseconds()) || synchronous != 1 {
		return ProbeHealth{}, incompatibleSchemaError{errors.New("The SQLite connection does not match storage policy")}
	}
	health.SchemaVersion, err = recordedThrough(ctx, conn)
	if err != nil {
		return ProbeHealth{}, err
	}
	var busy, frames, copied int
	if err := conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &frames, &copied); err != nil {
		return ProbeHealth{}, err
	}
	health.Open = true
	health.Synchronous = "normal"
	if _, err := conn.ExecContext(ctx, "CREATE VIRTUAL TABLE temp._tmt_fts5_check USING fts5(content); DROP TABLE temp._tmt_fts5_check;"); err != nil {
		return ProbeHealth{}, err
	}
	health.FTS5 = true
	return health, nil
}
