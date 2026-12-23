package sqliteopen

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
)

// Moment is a database as it is at one time. With a write-ahead log others go
// on writing meanwhile; with a rollback journal their commits wait.
type Moment struct {
	db   *sql.DB
	conn *sql.Conn
}

// Hold takes the moment of the database at path.
func Hold(ctx context.Context, path string) (_ *Moment, err error) {
	dsn, err := ConfigureDSN(url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(5000)"}, Options{NoFollow: true})
	if err != nil {
		return nil, err
	}
	m := &Moment{}
	if m.db, err = sql.Open("sqlite", dsn); err != nil {
		return nil, err
	}
	m.db.SetMaxOpenConns(1)
	if m.conn, err = m.db.Conn(ctx); err != nil {
		return nil, errors.Join(err, m.Close())
	}
	if err = begin(ctx, m.conn); err != nil {
		return nil, errors.Join(err, m.Close())
	}
	return m, nil
}

// begin starts a transaction, which takes its moment with the first read.
func begin(ctx context.Context, conn *sql.Conn) error {
	if _, err := conn.ExecContext(ctx, "BEGIN"); err != nil {
		return err
	}
	var tables int
	return conn.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&tables)
}

// Copy writes the database of that moment into the empty file at path.
func (m *Moment) Copy(ctx context.Context, path string) error {
	return OnlineBackup(ctx, m.conn, path, nil)
}

func (m *Moment) Close() error {
	if m.conn != nil {
		_, _ = m.conn.ExecContext(context.Background(), "ROLLBACK")
		_ = m.conn.Close()
	}
	return m.db.Close()
}
