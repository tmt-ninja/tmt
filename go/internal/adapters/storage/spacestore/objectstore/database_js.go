package objectstore

import (
	"errors"
	"syscall/js"
)

// SQLite connects a single synchronous invocation to the object's storage.
// Exceptions across the bridge may include SQL. Keep them out of responses.
type SQLite struct{ Bridge js.Value }

func (db SQLite) Transaction(fn func() error) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("storage transaction failed")
		}
	}()
	call := js.FuncOf(func(js.Value, []js.Value) any {
		err = fn()
		return err == nil
	})
	defer call.Release()
	if !db.Bridge.Call("transaction", call).Bool() && err == nil {
		return errors.New("storage transaction aborted")
	}
	return err
}

func (db SQLite) Query(q string, args ...any) (out [][]string, err error) {
	defer func() {
		if recover() != nil {
			out = nil
			err = errors.New("storage query failed")
		}
	}()
	for i, v := range args {
		if b, ok := v.(bool); ok {
			args[i] = 0
			if b {
				args[i] = 1
			}
		}
	}
	rows := db.Bridge.Call("query", q, args)
	out = make([][]string, rows.Length())
	for i := range out {
		row := rows.Index(i)
		out[i] = make([]string, row.Length())
		for j := range out[i] {
			out[i][j] = row.Index(j).String()
		}
	}
	return out, nil
}
