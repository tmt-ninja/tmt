package sqliteopen

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"net/url"

	"modernc.org/sqlite"
)

type backuper interface {
	NewBackup(string) (*sqlite.Backup, error)
}

// OnlineBackup copies conn's database into the new file at path through
// SQLite's online backup API. The caller reserves path and can optionally
// finalize the copy before closing it.
func OnlineBackup(ctx context.Context, conn *sql.Conn, path string, finish func(context.Context, driver.Conn) error) error {
	dsn := url.URL{Scheme: "file", Path: path, RawQuery: "mode=rw&_pragma=synchronous(FULL)"}
	dst, err := ConfigureDSN(dsn, Options{NoFollow: true})
	if err != nil {
		return err
	}
	return conn.Raw(func(driverConn any) error {
		source, ok := driverConn.(backuper)
		if !ok {
			return errors.New("SQLite driver has no online backup API")
		}
		backup, err := source.NewBackup(dst)
		if err != nil {
			return err
		}
		for {
			if err := ctx.Err(); err != nil {
				return errors.Join(err, backup.Finish())
			}
			more, err := backup.Step(128)
			if err != nil {
				return errors.Join(err, backup.Finish())
			}
			if !more {
				target, err := backup.Commit()
				if err != nil {
					return err
				}
				if finish == nil {
					return target.Close()
				}
				return errors.Join(finish(ctx, target), target.Close())
			}
		}
	})
}
