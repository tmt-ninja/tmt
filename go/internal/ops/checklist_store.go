package ops

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"

	"github.com/tmt-ninja/tmt/go/internal/extstate"
)

// Checklist persistence (checklist/store.rs, checklist/events.rs).

const (
	checklistLimit      = 64 * 1024 * 1024
	checklistRetainMS   = 30 * 24 * 60 * 60 * 1000
	checklistRetainRoom = 1000
	checklistMaxPage    = 500
)

type checklistStore struct {
	root     string
	roomID   ChecklistID
	memberID *ChecklistID
}

func newChecklistStore(dataRoot string, room ChecklistID, member *ChecklistID) (*checklistStore, *ChecklistError) {
	if !filepath.IsAbs(dataRoot) {
		return nil, checklistStorage("storage.root must return an absolute dataRoot.")
	}
	// Aliases are allowed only in the trusted public root.
	root, err := filepath.EvalSymlinks(dataRoot)
	if err != nil {
		if !fileExists(dataRoot) {
			root = dataRoot
		} else {
			return nil, checklistStorage(rustIOError(err))
		}
	}
	return &checklistStore{filepath.Join(root, "ops"), room, member}, nil
}

func (s *checklistStore) slot() Slot {
	key := string(s.roomID)
	if s.memberID != nil {
		// Both halves are canonical UUIDs, so this key cannot equal a room's.
		key += "/" + string(*s.memberID)
	}
	return Slot{Kind: "checklist", Key: key, Limit: checklistLimit}
}

func (s *checklistStore) decode(data []byte) (*ChecklistDocument, *ChecklistError) {
	if data == nil {
		return nil, nil
	}
	value, err := Decode(data)
	if err != nil {
		return nil, checklistStorage(err.Error())
	}
	document, cerr := decodeChecklist(value)
	if cerr != nil {
		return nil, cerr
	}
	if document.RoomID != s.roomID {
		return nil, checklistStorage("Checklist document belongs to another room UUID.")
	}
	if (document.MemberID == nil) != (s.memberID == nil) || document.MemberID != nil && *document.MemberID != *s.memberID {
		return nil, checklistStorage("Checklist document belongs to another conversation.")
	}
	return document, nil
}

func refusedChecklist(refusal *Refusal) *ChecklistError {
	if refusal.MayNotBeSaved {
		return checklistErr(ChecklistOutcomeUnknown, "Checklist replacement may have committed; original operation outcome remains unknown: "+refusal.Message)
	}
	if refusal.Cause == StateBusy {
		return checklistStorage(refusal.Message + " " + stateRetry)
	}
	return checklistStorage(refusal.Message)
}

func (s *checklistStore) read() (*ChecklistDocument, *ChecklistError) {
	db, refusal := OpenExistingStateDatabase(s.root)
	if refusal != nil {
		return nil, refusedChecklist(refusal)
	}
	if db == nil {
		return nil, nil
	}
	defer db.Close()
	data, refusal := db.Read(s.slot())
	if refusal != nil {
		return nil, refusedChecklist(refusal)
	}
	return s.decode(data)
}

// ChecklistEvent is one logged mutation.
type ChecklistEvent struct {
	ID          uint64
	RoomID      string
	MemberID    *string
	ChecklistID string
	ItemID      *string
	ActorID     string
	AtMS        uint64
	Action      string
	Revision    uint64
}

// ChecklistPage is one page of events after a cursor.
type ChecklistPage struct {
	Events     []ChecklistEvent
	NextCursor uint64
	More       bool
	// Gap is "legacy", "pruned" or empty.
	Gap string
}

func (s *checklistStore) events(after, limit uint64) (ChecklistPage, *ChecklistError) {
	db, refusal := OpenExistingStateDatabase(s.root)
	if refusal != nil {
		return ChecklistPage{}, refusedChecklist(refusal)
	}
	if db == nil {
		return ChecklistPage{NextCursor: after}, nil
	}
	defer db.Close()
	var page ChecklistPage
	if refusal := db.Snapshot(func(tx *extstate.Tx) error {
		var err error
		page, err = readChecklistEvents(tx, s.slot().Key, after, limit)
		return err
	}); refusal != nil {
		return ChecklistPage{}, refusedChecklist(refusal)
	}
	return page, nil
}

func readChecklistEvents(tx *extstate.Tx, key string, after, limit uint64) (ChecklistPage, error) {
	limit = min(max(limit, 1), checklistMaxPage)
	ctx := context.Background()
	rows, err := tx.QueryContext(ctx, `SELECT id, room_id, member_id, checklist_id, item_id, actor_id, at_ms, action, revision
         FROM checklist_events WHERE checklist_key = ?1 AND id > ?2 ORDER BY id LIMIT ?3`, key, int64(after), int64(limit+1))
	if err != nil {
		return ChecklistPage{}, err
	}
	defer rows.Close()
	var events []ChecklistEvent
	for rows.Next() {
		var event ChecklistEvent
		var id, at, revision int64
		var member, item sql.NullString
		if err := rows.Scan(&id, &event.RoomID, &member, &event.ChecklistID, &item, &event.ActorID, &at, &event.Action, &revision); err != nil {
			return ChecklistPage{}, err
		}
		if id < 0 || at < 0 || revision < 0 {
			return ChecklistPage{}, errors.New("Conversion error from type Integer at index: 0, out of range integral type conversion attempted")
		}
		event.ID, event.AtMS, event.Revision = uint64(id), uint64(at), uint64(revision)
		if member.Valid {
			event.MemberID = &member.String
		}
		if item.Valid {
			event.ItemID = &item.String
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return ChecklistPage{}, err
	}
	page := ChecklistPage{More: uint64(len(events)) > limit, NextCursor: after}
	if page.More {
		events = events[:limit]
	}
	page.Events = events
	if len(events) > 0 {
		page.NextCursor = events[len(events)-1].ID
	}
	var legacy, pruned int64
	err = tx.QueryRowContext(ctx, "SELECT legacy, pruned_through FROM checklist_event_floor WHERE checklist_key = ?1", key).Scan(&legacy, &pruned)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return ChecklistPage{}, err
	case pruned > 0 && uint64(pruned) > after:
		page.Gap = "pruned"
	case legacy == 1 && after == 0:
		page.Gap = "legacy"
	}
	return page, nil
}

func appendChecklistEvent(tx *extstate.Tx, key string, room ChecklistID, member *ChecklistID, checklist ChecklistID, event *AppliedChange, existed bool) error {
	ctx := context.Background()
	if existed {
		if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO checklist_event_floor(checklist_key, legacy)
             SELECT ?1, 1 WHERE NOT EXISTS (SELECT 1 FROM checklist_events WHERE checklist_key = ?1)`, key); err != nil {
			return err
		}
	}
	var memberID, itemID any
	if member != nil {
		memberID = string(*member)
	}
	if event.ItemID != nil {
		itemID = string(*event.ItemID)
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO checklist_events(checklist_key, room_id, member_id, checklist_id, item_id, actor_id, at_ms, action, revision)
         VALUES (?1, ?2, ?3, ?4, ?5, ?6, ?7, ?8, ?9)`, key, string(room), memberID, string(checklist), itemID, string(event.By), int64(event.AtMS), event.Action, int64(event.Revision)); err != nil {
		return err
	}
	oldest := int64(0)
	if event.AtMS > checklistRetainMS {
		oldest = int64(event.AtMS - checklistRetainMS)
	}
	beyond := "(at_ms < ?2 OR id <= COALESCE((SELECT id FROM checklist_events WHERE room_id = ?1 ORDER BY id DESC LIMIT 1 OFFSET ?3), 0))"
	if _, err := tx.ExecContext(ctx, `INSERT INTO checklist_event_floor(checklist_key, legacy, pruned_through)
             SELECT checklist_key, 0, MAX(id) FROM checklist_events WHERE room_id = ?1 AND `+beyond+` GROUP BY checklist_key
             ON CONFLICT(checklist_key) DO UPDATE SET pruned_through = MAX(pruned_through, excluded.pruned_through)`, string(room), oldest, int64(checklistRetainRoom)); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "DELETE FROM checklist_events WHERE room_id = ?1 AND "+beyond, string(room), oldest, int64(checklistRetainRoom))
	return err
}

// update applies change to the stored document and logs its event, all in
// one transaction; an unchanged document writes nothing.
func (s *checklistStore) update(change func(document **ChecklistDocument) (*AppliedChange, *ChecklistError)) *ChecklistError {
	db, refusal := OpenStateDatabase(s.root)
	if refusal != nil {
		return refusedChecklist(refusal)
	}
	defer db.Close()
	slot := s.slot()
	var logged *AppliedChange
	var checklistID ChecklistID
	existed := false
	err := db.Update(slot, func(current []byte) ([]byte, error) {
		document, err := s.decode(current)
		if err != nil {
			return nil, err
		}
		before := document.clone()
		event, cerr := change(&document)
		if cerr != nil {
			return nil, cerr
		}
		if document.equal(before) {
			return nil, nil
		}
		if document == nil {
			return nil, checklistStorage("Checklist documents cannot be removed.")
		}
		if err := document.validate(); err != nil {
			return nil, err
		}
		if document.RoomID != s.roomID || (document.MemberID == nil) != (s.memberID == nil) || document.MemberID != nil && *document.MemberID != *s.memberID {
			return nil, checklistStorage("Candidate room or conversation UUID changed.")
		}
		data := []byte(Encode(document.encode()))
		if len(data) > checklistLimit {
			return nil, checklistStorage("Checklist document exceeds the 64 MiB implementation limit.")
		}
		logged, checklistID, existed = event, document.ChecklistID, before != nil
		return data, nil
	}, func(tx *extstate.Tx) error {
		if logged == nil {
			return nil
		}
		if err := appendChecklistEvent(tx, slot.Key, s.roomID, s.memberID, checklistID, logged, existed); err != nil {
			return checklistStorage(sqliteMessage(err))
		}
		return nil
	})
	var cerr *ChecklistError
	var refused *Refusal
	switch {
	case err == nil:
		return nil
	case errors.As(err, &cerr):
		return cerr
	case errors.As(err, &refused):
		return refusedChecklist(refused)
	}
	return checklistStorage(err.Error())
}
