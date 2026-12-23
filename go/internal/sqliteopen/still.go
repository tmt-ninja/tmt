package sqliteopen

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
)

// OpenStill opens a database on one connection, for During.
func OpenStill(dsn string) (*sql.DB, error) {
	named, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// It has no connection yet, and only names the driver.
	db := sql.OpenDB(stillConnector{dsn, named.Driver()})
	if err := named.Close(); err != nil {
		return nil, errors.Join(err, db.Close())
	}
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	return db, nil
}

// During runs read while every transaction and query of a database from
// OpenStill sees the moment at which this call began. As with Hold, others go
// on writing with a write-ahead log, and with a rollback journal their commits
// wait. An error of read comes back as it is.
func During(ctx context.Context, db *sql.DB, read func() error) error {
	err := still(ctx, db, true, func(conn *sql.Conn) error { return begin(ctx, conn) })
	if err != nil {
		return err
	}
	failure := read()
	// The commit is refused if the moment was lost on the way.
	err = still(ctx, db, false, func(conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, "COMMIT")
		return err
	})
	if failure != nil {
		return failure
	}
	return err
}

func still(ctx context.Context, db *sql.DB, held bool, change func(*sql.Conn) error) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	if err = change(conn); err == nil {
		err = conn.Raw(func(raw any) error {
			c, ok := raw.(*stillConn)
			if !ok {
				return errors.New("this SQLite database was not opened to stay at one moment")
			}
			c.held = held
			return nil
		})
	}
	return errors.Join(err, conn.Close())
}

type stillConnector struct {
	dsn    string
	sqlite driver.Driver
}

func (c stillConnector) Driver() driver.Driver { return c.sqlite }

func (c stillConnector) Connect(context.Context) (driver.Conn, error) {
	conn, err := c.sqlite.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	whole, ok := conn.(sqliteConn)
	if !ok {
		return nil, errors.Join(errors.New("SQLite driver lacks a connection method"), conn.Close())
	}
	return &stillConn{sqliteConn: whole}, nil
}

// sqliteConn is what database/sql and OnlineBackup use of the driver's connection.
type sqliteConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
	backuper
}

// stillConn, while held, is inside the transaction that keeps the moment.
type stillConn struct {
	sqliteConn
	held bool
}

func (c *stillConn) BeginTx(ctx context.Context, options driver.TxOptions) (driver.Tx, error) {
	if c.held {
		return within{}, nil
	}
	return c.sqliteConn.BeginTx(ctx, options)
}

// within is a transaction inside the one that keeps the moment, and ends nothing.
type within struct{}

func (within) Commit() error   { return nil }
func (within) Rollback() error { return nil }
