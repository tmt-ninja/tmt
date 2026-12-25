package page

import (
	"github.com/tmt-ninja/tmt/go/internal/adapters/storage/colabstore"
	"slices"
	"strconv"
)

// EditLocks includes release tombstones. The decoder validates each cell,
// and foldSnapshot checks its writer, space, page and epoch before projection.
func (v *View) EditLocks() []Object {
	winners := map[string]Object{}
	for writer, roots := range v.Own {
		if !v.ownerDevice(writer) {
			continue
		}
		for _, value := range object(roots["messages"]) {
			lock := object(value)
			if lock["kind"] != "edit-lock" {
				continue
			}
			id := str(object(lock["holder"])["id"])
			old := winners[id]
			if lockRevision(lock) > lockRevision(old) || lockRevision(lock) == lockRevision(old) && writer > str(old["senderDevice"]) {
				winners[id] = lock
			}
		}
	}
	ids := make([]string, 0, len(winners))
	for id := range winners {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	locks := make([]Object, 0, len(ids))
	for _, id := range ids {
		locks = append(locks, winners[id])
	}
	return locks
}

// Locked reports an edit lock its holder has not released.
func (v *View) Locked() bool {
	return slices.ContainsFunc(v.EditLocks(), func(lock Object) bool { return lock["released"] != true })
}

func lockRevision(lock Object) uint64 {
	n, _ := strconv.ParseUint(str(lock["revision"]), 10, 64)
	return n
}

// LockRecords makes one own-stream batch from this exact view. Only the
// captured lock IDs may be released, never a replacement by the same holder.
func (v *View) LockRecords(writer string, release []string, holder, target Object, id string) ([]Record, error) {
	return v.LockRecordsAfter(v.EditLocks(), writer, release, holder, target, id)
}

// LockRecordsAfter is LockRecords for a page whose locks have become locks.
func (v *View) LockRecordsAfter(locks []Object, writer string, release []string, holder, target Object, id string) ([]Record, error) {
	a := v.snapshot.Authority
	records := []Record{}
	add := func(who, where Object, lockID string, revision uint64, released bool) {
		action := Object{"version": 1, "kind": "edit-lock", "spaceId": a.Space, "pageId": a.Page, "epoch": number(a.Policy.Epoch), "senderDevice": writer, "lockId": lockID, "holder": who, "target": where, "revision": number(revision), "released": released}
		records = append(records, Record{"messages", str(who["id"]) + ":edit-lock", action})
	}
	live := 0
	revision := uint64(1)
	for _, lock := range locks {
		who := object(lock["holder"])
		if holder != nil && who["id"] == holder["id"] {
			revision = lockRevision(lock) + 1
			continue
		}
		if lock["released"] == true {
			continue
		}
		if slices.Contains(release, str(lock["lockId"])) {
			add(who, object(lock["target"]), str(lock["lockId"]), lockRevision(lock)+1, true)
		} else if lock["senderDevice"] == writer {
			live++
		}
	}
	if holder != nil {
		if live >= 8 {
			return nil, colabstore.ErrCapacity
		}
		add(holder, target, id, revision, false)
	}
	if len(records) > 32 {
		return nil, colabstore.ErrCapacity
	}
	return records, nil
}
