package objects

import (
	"database/sql"
	"math"
)

func rounded(n int64) int64 { return (n + block - 1) / block * block }

func (o operation) usage(ns *ID) (Usage, error) {
	return o.totals(o.db, o.ext, ns)
}

// One statement gives both tables the same snapshot. SQLite refuses a
// signed SUM overflow. Check the fixed charges separately before adding.
func (o operation) totals(q queryer, ext string, ns *ID) (Usage, error) {
	var args []any
	filter := ""
	if ext != "" {
		filter = " WHERE extension=?1"
		args = append(args, ext)
	}
	if ns != nil {
		filter += " AND namespace=?2"
		args = append(args, ns[:])
	}
	var u Usage
	var fences, trees uint64
	err := q.QueryRowContext(o.ctx, `SELECT COALESCE(SUM(payload_charged),0),
COALESCE(SUM(entry_held),0),COALESCE(SUM(phase IN ('staging','committing')),0),COUNT(*),
(SELECT COUNT(*) FROM namespaces`+filter+`),
(SELECT COUNT(DISTINCT extension) FROM namespaces`+filter+`) FROM intents`+filter, args...).Scan(
		&u.ChargedBytes, &u.Entries, &u.ActiveUploads, &u.RetainedIdentities, &fences, &trees)
	if err != nil {
		return Usage{}, err
	}
	if ns != nil {
		trees = 0
	}
	if ext == "" {
		u.ChargedBytes += ledgerBase
	}
	for _, cost := range []struct{ count, unit uint64 }{{fences, fence}, {trees, treeBase}, {uint64(u.RetainedIdentities), record}} {
		if cost.count > (math.MaxUint64-u.ChargedBytes)/cost.unit {
			return Usage{}, ErrUnavailable
		}
		u.ChargedBytes += cost.count * cost.unit
	}
	return u, nil
}

// A nil spec reserves only a new removal fence. Refusal order is observable.
func (o operation) reserve(tx *sql.Tx, ns ID, newNamespace bool, s *Spec) error {
	if o.unmeasured.Load() {
		return ErrUnavailable
	}
	all, err := o.totals(tx, "", nil)
	if err != nil {
		return err
	}
	ext, err := o.totals(tx, o.ext, nil)
	if err != nil {
		return err
	}
	space, err := o.totals(tx, o.ext, &ns)
	if err != nil {
		return err
	}
	q := o.quotas
	var added uint64
	if newNamespace {
		added = fence
	}
	if s != nil {
		added += record + uint64(rounded(s.Length))
		switch {
		case all.ActiveUploads >= q.ActiveIntents:
			return Capacity("active intents")
		case ext.RetainedIdentities >= q.RetainedExtension:
			return Capacity("retained extension")
		case all.RetainedIdentities >= q.RetainedInstallation:
			return Capacity("retained installation")
		case space.Entries >= q.NamespaceEntries:
			return Capacity("namespace entries")
		case ext.Entries >= q.ExtensionEntries:
			return Capacity("extension entries")
		case all.Entries >= q.InstallationEntries:
			return Capacity("installation entries")
		}
	}
	shared := added
	if ext.ChargedBytes == 0 {
		shared += treeBase
	}
	for _, check := range []struct {
		used, add, max uint64
		limit          Capacity
	}{
		{space.ChargedBytes, added, q.NamespaceBytes, "namespace bytes"},
		{ext.ChargedBytes, shared, q.ExtensionBytes, "extension bytes"},
		{all.ChargedBytes, shared, q.InstallationBytes, "installation bytes"},
	} {
		if check.add > math.MaxUint64-check.used {
			return ErrUnavailable
		}
		if check.used+check.add > check.max {
			return check.limit
		}
	}
	return nil
}
