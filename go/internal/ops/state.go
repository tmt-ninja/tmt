package ops

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"github.com/tmt-ninja/tmt/go/internal/extstate"
)

// The Ops state database <dataRoot>/ops/ops.db (tmt-ops state.rs): JSON
// documents by kind and key, plus the checklist event log.

const (
	stateFileName = "ops.db"
	stateRetry    = "Run the same command again."
)

var stateMigrations = []extstate.Migration{
	{Name: "documents", SQL: "CREATE TABLE documents(kind TEXT NOT NULL, key TEXT NOT NULL, body BLOB NOT NULL, PRIMARY KEY(kind, key)) WITHOUT ROWID;"},
	{Name: "checklist_events", SQL: `CREATE TABLE checklist_events(
                id INTEGER PRIMARY KEY AUTOINCREMENT,
                checklist_key TEXT NOT NULL,
                room_id TEXT NOT NULL,
                member_id TEXT,
                checklist_id TEXT NOT NULL,
                item_id TEXT,
                actor_id TEXT NOT NULL,
                at_ms INTEGER NOT NULL,
                action TEXT NOT NULL CHECK(action IN ('add','edit','assign','unassign','complete','reopen','archive','restore','delete','reorder')),
                revision INTEGER NOT NULL
            );
            CREATE INDEX checklist_events_by_list ON checklist_events(checklist_key, id);
            CREATE INDEX checklist_events_by_room ON checklist_events(room_id, id);
            CREATE TABLE checklist_event_floor(
                checklist_key TEXT PRIMARY KEY,
                legacy INTEGER NOT NULL CHECK(legacy IN (0, 1)),
                pruned_through INTEGER NOT NULL DEFAULT 0
            ) WITHOUT ROWID;
            INSERT INTO checklist_event_floor(checklist_key, legacy) SELECT key, 1 FROM documents WHERE kind = 'checklist';`},
}

// StateCause classifies a refused state access.
type StateCause uint8

const (
	StateBusy StateCause = iota
	StateNewer
	StateFailed
)

// Refusal is a state access that did not happen, or may not have.
type Refusal struct {
	Cause         StateCause
	Message       string
	MayNotBeSaved bool
}

func (r *Refusal) Error() string { return r.Message }

func refusalFrom(err error) *Refusal {
	var state *extstate.Error
	if !errors.As(err, &state) {
		return &Refusal{Cause: StateFailed, Message: err.Error()}
	}
	switch {
	case state.Timeout:
		saved := "so nothing was saved"
		if state.MaybeSaved {
			saved = "so the change may not be saved"
		}
		return &Refusal{StateBusy, "Another Ops process still holds the state database (" + state.Operation + " gave up after 5 s), " + saved + ".", state.MaybeSaved}
	case state.Newer():
		return &Refusal{Cause: StateNewer, Message: state.Path + " was written by a newer Ops and was not changed. Upgrade Ops (`tmt extension upgrade ops` or `tmt upgrade`), then run the command again."}
	}
	return &Refusal{StateFailed, state.Error(), state.MayNotBeSaved()}
}

func layoutRefusal(err error) *Refusal {
	var state *extstate.Error
	if errors.As(err, &state) && state.Reason == "state must have the required owner, mode and regular-file type" {
		return &Refusal{Cause: StateFailed, Message: "The Ops state directory must be a directory you own with mode 0700."}
	}
	return &Refusal{Cause: StateFailed, Message: "The Ops state directory is unavailable: " + err.Error() + "."}
}

// Slot is one document.
type Slot struct {
	Kind, Key string
	Limit     int
}

// StateDatabase is an open ops.db.
type StateDatabase struct{ store *extstate.Store }

func splitStateRoot(root string) (string, string, *Refusal) {
	if !filepath.IsAbs(root) || filepath.Base(root) == "/" {
		return "", "", &Refusal{Cause: StateFailed, Message: "The selected Ops state root must be an absolute path."}
	}
	return filepath.Dir(root), filepath.Base(root), nil
}

// OpenStateDatabase creates the state root and database as needed.
func OpenStateDatabase(root string) (*StateDatabase, *Refusal) {
	data, subtree, refusal := splitStateRoot(root)
	if refusal != nil {
		return nil, refusal
	}
	layout, err := extstate.OpenLayout(data, subtree, []string{stateFileName})
	if err != nil {
		return nil, layoutRefusal(err)
	}
	return openStateOn(layout)
}

// OpenExistingStateDatabase opens ops.db only if it exists.
func OpenExistingStateDatabase(root string) (*StateDatabase, *Refusal) {
	data, subtree, refusal := splitStateRoot(root)
	if refusal != nil {
		return nil, refusal
	}
	layout, err := extstate.ExistingLayout(data, subtree, []string{stateFileName})
	if err != nil {
		return nil, layoutRefusal(err)
	}
	if layout == nil || !fileExists(filepath.Join(layout.Directory, stateFileName)) {
		return nil, nil
	}
	return openStateOn(layout)
}

func openStateOn(layout *extstate.Layout) (*StateDatabase, *Refusal) {
	store, err := extstate.OpenStore(context.Background(), layout, stateFileName, stateMigrations, stateRetry)
	if err != nil {
		return nil, refusalFrom(err)
	}
	return &StateDatabase{store}, nil
}

// Close releases the database.
func (d *StateDatabase) Close() { d.store.Close() }

func selectSlot(tx *extstate.Tx, slot Slot) ([]byte, error) {
	var body []byte
	err := tx.QueryRowContext(context.Background(), "SELECT body FROM documents WHERE kind = ?1 AND key = ?2", slot.Kind, slot.Key).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if body == nil && err == nil {
		body = []byte{}
	}
	return body, err
}

type stateSQLError struct{ err error }

func (e stateSQLError) Error() string { return e.err.Error() }

// Read returns the slot's bytes, nil when absent.
func (d *StateDatabase) Read(slot Slot) ([]byte, *Refusal) {
	var stored []byte
	err := d.store.Read(context.Background(), func(tx *extstate.Tx) error {
		body, err := selectSlot(tx, slot)
		if err != nil {
			return stateSQLError{err}
		}
		stored = body
		return nil
	})
	if err != nil {
		return nil, sqlRefusal(err)
	}
	return stored, nil
}

// Snapshot runs read in one query-only transaction.
func (d *StateDatabase) Snapshot(read func(*extstate.Tx) error) *Refusal {
	if err := d.store.Read(context.Background(), func(tx *extstate.Tx) error {
		if err := read(tx); err != nil {
			return stateSQLError{err}
		}
		return nil
	}); err != nil {
		return sqlRefusal(err)
	}
	return nil
}

func sqlRefusal(err error) *Refusal {
	var sqlErr stateSQLError
	if errors.As(err, &sqlErr) {
		return &Refusal{Cause: StateFailed, Message: "Ops state database: " + sqliteMessage(sqlErr.err)}
	}
	return refusalFrom(err)
}

// changeError carries a caller's change failure through the transaction.
type changeError struct{ err error }

func (e changeError) Error() string { return e.err.Error() }

// Update replaces the slot with change(current) and runs beforeCommit in the
// same transaction. A nil next keeps the document. Caller errors return as
// themselves; state failures as *Refusal.
func (d *StateDatabase) Update(slot Slot, change func(current []byte) ([]byte, error), beforeCommit func(*extstate.Tx) error) error {
	oversized := false
	err := d.store.Write(context.Background(), func(tx *extstate.Tx) error {
		current, err := selectSlot(tx, slot)
		if err != nil {
			return stateSQLError{err}
		}
		next, err := change(current)
		if err != nil {
			return changeError{err}
		}
		if next != nil {
			if len(next) > slot.Limit {
				oversized = true
				return changeError{nil}
			}
			if _, err := tx.ExecContext(context.Background(), "INSERT INTO documents(kind, key, body) VALUES(?1, ?2, ?3) ON CONFLICT(kind, key) DO UPDATE SET body = excluded.body", slot.Kind, slot.Key, next); err != nil {
				return stateSQLError{err}
			}
		}
		if beforeCommit != nil {
			if err := beforeCommit(tx); err != nil {
				return changeError{err}
			}
		}
		return nil
	})
	var caller changeError
	switch {
	case err == nil:
		return nil
	case oversized:
		return &Refusal{Cause: StateFailed, Message: "The document would exceed its " + strconv.Itoa(slot.Limit/(1024*1024)) + " MiB limit."}
	case errors.As(err, &caller):
		return caller.err
	}
	return sqlRefusal(err)
}

func sqliteMessage(err error) string { return extstate.SQLiteText(err) }

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
