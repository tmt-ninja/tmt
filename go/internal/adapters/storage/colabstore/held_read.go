package colabstore

import (
	"context"
	"database/sql/driver"
	"errors"

	"modernc.org/sqlite"
)

// HoldRead keeps a store opened by Read as it is now, until Close: everything
// read after it is one state of the space, whatever others commit meanwhile.
// With a write-ahead log they go on; with a rollback journal their commits
// wait, so do nothing slow besides reading before Close.
func (s *Store) HoldRead(ctx context.Context) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	if err = conn.Raw(func(driverConn any) error {
		reader, ok := driverConn.(*readConn)
		if !ok {
			return errors.New("only a read-only Colab store can be held")
		}
		reader.connector.held = true
		return nil
	}); err != nil {
		return err
	}
	if _, err = conn.ExecContext(ctx, "BEGIN"); err != nil {
		return err
	}
	// A transaction takes its moment with the first read.
	var tables int
	return conn.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_schema").Scan(&tables)
}

// readConnector opens the one connection of a read-only store. Once that is
// held, the transactions of the store's methods are parts of the held one.
type readConnector struct {
	driver.Connector
	held bool
}

func (c *readConnector) Connect(ctx context.Context) (driver.Conn, error) {
	if c.held {
		// Another connection would show another moment.
		return nil, errors.New("the Colab store connection was lost during a read")
	}
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	inner, ok := conn.(sqliteConn)
	if !ok {
		return nil, errors.Join(errors.New("unexpected SQLite driver connection"), conn.Close())
	}
	return &readConn{inner, c}, nil
}

// sqliteConn is all that database/sql and an online backup use of a connection
// of this driver.
type sqliteConn interface {
	driver.Conn
	driver.ConnBeginTx
	driver.ConnPrepareContext
	driver.ExecerContext
	driver.QueryerContext
	driver.Pinger
	driver.SessionResetter
	driver.Validator
	NewBackup(string) (*sqlite.Backup, error)
}

type readConn struct {
	sqliteConn
	connector *readConnector
}

func (c *readConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if c.connector.held {
		return heldPart{}, nil
	}
	return c.sqliteConn.BeginTx(ctx, opts)
}

// heldPart ends without ending the held transaction. It has nothing to undo:
// the store is read-only.
type heldPart struct{}

func (heldPart) Commit() error   { return nil }
func (heldPart) Rollback() error { return nil }
