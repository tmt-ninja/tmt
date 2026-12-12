package objects

import "errors"

func (o operation) reconcile() error {
	rows, err := collect(o.db.QueryContext(o.ctx, `SELECT `+columns+` FROM intents
WHERE phase IN ('staging','committing','discarding','expiring','removing')
OR (phase='committed' AND staged=1) ORDER BY adopted_ms,extension,intent`))
	if err != nil {
		return err
	}
	for _, r := range rows {
		o.ext = r.ext
		_, err := withIntent(o, r.Intent, func(current row) (struct{}, error) { return struct{}{}, o.settle(current) })
		if err != nil {
			return err
		}
	}
	pending, err := o.db.QueryContext(o.ctx, "SELECT extension,namespace FROM namespaces WHERE state='removing' ORDER BY extension,namespace")
	if err != nil {
		return err
	}
	defer pending.Close()
	var fences []scoped
	for pending.Next() {
		var ext string
		var ns []byte
		if err := pending.Scan(&ext, &ns); err != nil {
			return err
		}
		if !validExtension(ext) || len(ns) != 32 {
			return ErrUnavailable
		}
		fences = append(fences, scoped{ext, ID(ns)})
	}
	if err := pending.Err(); err != nil {
		return err
	}
	for _, f := range fences {
		o.ext = f.ext
		if err := o.finishNamespace(f.id); err != nil {
			return err
		}
	}
	var unsettled bool
	err = o.db.QueryRowContext(o.ctx, `SELECT EXISTS(SELECT 1 FROM namespaces WHERE state='removing')
OR EXISTS(SELECT 1 FROM intents WHERE phase IN ('committing','discarding','expiring','removing')
OR (phase='committed' AND staged=1))`).Scan(&unsettled)
	if err != nil {
		return err
	}
	if unsettled {
		return ErrUnavailable
	}
	return nil
}

func (o operation) settle(r row) error {
	switch r.phase {
	case "staging":
		if o.now() >= r.expires {
			if err := o.mark(&r, "expiring"); err != nil {
				return err
			}
			return o.finishClose(r)
		}
		f, err := o.staging(r.Intent, false)
		if err != nil {
			return err
		}
		var size int64
		if f != nil {
			defer f.Close()
			info, err := f.Stat()
			if err != nil {
				return err
			}
			size = info.Size()
		}
		if size < r.received {
			return o.unknown(r)
		}
		if size > r.received {
			return trim(f, r.received)
		}
	case "committing":
		err := o.publish(r)
		if errors.Is(err, ErrUnavailable) {
			current, readErr := o.fetch(o.db, r.Intent)
			if readErr == nil && current.phase == "unknown" {
				return nil
			}
		}
		return err
	case "committed":
		if r.staged {
			if err := o.unstage(r.Intent); err != nil {
				return err
			}
			return o.clearStaged(r)
		}
	case "expiring", "discarding":
		return o.finishClose(r)
	case "removing":
		state, err := o.namespace(o.db, r.Key.Namespace)
		if err != nil {
			return err
		}
		if state == "open" {
			return o.finishObject(r)
		}
	}
	return nil
}
