package spacestore

import (
	"cmp"
	"context"
	"encoding/json"
	"strconv"
)

// WorkMark names a page or a to-do (page:block) and what it was seen as: done or blocked.
type WorkMark struct {
	Item string `json:"item"`
	Kind string `json:"kind"`
}

// WorkTimes says since when. It is the last activity that the page had when a
// list first saw the item so, which is not when it happened.
type WorkTimes map[WorkMark]int64

func (r *Reading) WorkTimes(ctx context.Context) (WorkTimes, error) {
	rows, err := r.tx.QueryContext(ctx, "SELECT item,kind,at_ms FROM work_observed")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	times := WorkTimes{}
	for rows.Next() {
		var mark WorkMark
		var at int64
		if err := rows.Scan(&mark.Item, &mark.Kind, &at); err != nil {
			return nil, err
		}
		times[mark] = at
	}
	return times, rows.Err()
}

// StampWork keeps the times that began and drops those that ended, as the list
// with this token saw them. It refuses when the space has changed since, so
// nothing is kept of a page deleted or edited meanwhile, and it does not wait
// for another program that writes. The caller holds the serve's write lock.
func (s *Store) StampWork(ctx context.Context, token string, began WorkTimes, ended []WorkMark) (err error) {
	type stamp struct {
		WorkMark
		At int64 `json:"at"`
	}
	stamps := make([]stamp, 0, len(began))
	for mark, at := range began {
		stamps = append(stamps, stamp{mark, at})
	}
	added, err := json.Marshal(stamps)
	if err != nil {
		return err
	}
	dropped, err := json.Marshal(ended)
	if err != nil {
		return err
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	var wait int
	if err := conn.QueryRowContext(ctx, "PRAGMA busy_timeout").Scan(&wait); err != nil {
		return err
	}
	// The store has one connection, so what it waits is put back whatever happens.
	defer func() {
		_, e := conn.ExecContext(context.WithoutCancel(ctx), "PRAGMA busy_timeout="+strconv.Itoa(wait))
		err = cmp.Or(err, e)
	}()
	if _, err := conn.ExecContext(ctx, "PRAGMA busy_timeout=0"); err != nil {
		return err
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if now, err := listToken(ctx, tx); err != nil {
		return err
	} else if now != token {
		return ErrConflict
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM work_observed WHERE (item,kind) IN
(SELECT value->>'$.item',value->>'$.kind' FROM json_each(?))`, string(dropped)); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO work_observed(item,kind,at_ms)
SELECT value->>'$.item',value->>'$.kind',value->>'$.at' FROM json_each(?)`, string(added)); err != nil {
		return err
	}
	return tx.Commit()
}
