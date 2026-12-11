package storage

import (
	"context"
	"database/sql"
	"strings"

	"github.com/tmt-ninja/tmt/go/internal/core"
)

// Mirrors native extension_hooks.rs::CAPTURE_SQL. The TEMP rows follow the
// same transaction as the durable write and only carry typed evidence.
const lifecycleCaptureSQL = `
CREATE TEMP TABLE IF NOT EXISTS tmt_lifecycle_events (
  seq INTEGER PRIMARY KEY,
  kind TEXT NOT NULL,
  subject TEXT NOT NULL,
  lifetime TEXT,
  revision INTEGER,
  retired INTEGER NOT NULL
);
CREATE TEMP TRIGGER IF NOT EXISTS tmt_identity_created AFTER INSERT ON main.identities BEGIN
  INSERT INTO tmt_lifecycle_events (kind, subject, lifetime, retired)
  VALUES ('identity.created', NEW.id, NEW.lifetime, NEW.retired_at_ms IS NOT NULL);
END;
CREATE TEMP TRIGGER IF NOT EXISTS tmt_identity_retired AFTER UPDATE OF retired_at_ms ON main.identities
WHEN OLD.retired_at_ms IS NULL AND NEW.retired_at_ms IS NOT NULL BEGIN
  INSERT INTO tmt_lifecycle_events (kind, subject, lifetime, retired)
  VALUES ('identity.retired', NEW.id, NEW.lifetime, 1);
END;
CREATE TEMP TRIGGER IF NOT EXISTS tmt_identity_renamed AFTER UPDATE OF name ON main.identities
WHEN OLD.name IS NOT NEW.name AND NEW.retired_at_ms IS NULL BEGIN
  INSERT INTO tmt_lifecycle_events (kind, subject, lifetime, retired)
  VALUES ('identity.renamed', NEW.id, NEW.lifetime, 0);
END;
CREATE TEMP TRIGGER IF NOT EXISTS tmt_room_created AFTER INSERT ON main.office_meeting_rooms BEGIN
  INSERT INTO tmt_lifecycle_events (kind, subject, revision, retired)
  VALUES ('room.created', NEW.room_id, NEW.revision, NEW.retired);
END;
CREATE TEMP TRIGGER IF NOT EXISTS tmt_room_changed AFTER UPDATE ON main.office_meeting_rooms
WHEN NEW.revision IS NOT OLD.revision BEGIN
  INSERT INTO tmt_lifecycle_events (kind, subject, revision, retired)
  VALUES (CASE WHEN OLD.retired = 0 AND NEW.retired = 1 THEN 'room.retired' ELSE 'room.updated' END,
          NEW.room_id, NEW.revision, NEW.retired);
END;`

const clearLifecycleSQL = "DELETE FROM temp.tmt_lifecycle_events"

func (s *Storage) transactWithLifecycle(ctx context.Context, fn func(records) error) error {
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return err
	}
	var events []core.LifecycleObservation
	defer func() {
		// A sink may safely read committed data using the same storage handle.
		_ = conn.Close()
		if len(events) != 0 {
			s.lifecycleSink(events)
		}
	}()

	// Install on this physical connection. The pool may replace it between
	// writes. As in native, an unavailable collector must not fail a write.
	_, setupErr := conn.ExecContext(ctx, lifecycleCaptureSQL)
	if setupErr == nil {
		_, setupErr = conn.ExecContext(ctx, clearLifecycleSQL)
	}
	if err := transactOn(ctx, s.beginOn(conn), false, fn); err != nil {
		return err
	}
	if setupErr != nil {
		return nil
	}
	events, _ = drainLifecycle(context.WithoutCancel(ctx), conn)
	return nil
}

func drainLifecycle(ctx context.Context, conn *sql.Conn) ([]core.LifecycleObservation, error) {
	rows, err := conn.QueryContext(ctx, "SELECT kind, subject, lifetime, revision, retired FROM temp.tmt_lifecycle_events ORDER BY seq")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var events []core.LifecycleObservation
	for rows.Next() {
		var event core.LifecycleObservation
		var subject string
		if err := rows.Scan(&event.Kind, &subject, &event.Lifetime, &event.Revision, &event.Retired); err != nil {
			return nil, err
		}
		if strings.HasPrefix(event.Kind, "identity.") {
			id := core.IdentityID(subject)
			event.IdentityID = &id
		} else {
			id := core.RoomID(subject)
			event.RoomID = &id
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if _, err := conn.ExecContext(ctx, clearLifecycleSQL); err != nil {
		return nil, err
	}
	return events, nil
}
