-- A kept input survives ordinary request expiry without extending request retention.
CREATE TABLE kept_messages (
 owner_id TEXT NOT NULL REFERENCES identities(id),
 request_id TEXT NOT NULL,
 member_id TEXT NOT NULL REFERENCES identities(id),
 at_ms INTEGER NOT NULL CHECK(at_ms BETWEEN 1 AND 9007199254740991),
 body TEXT NOT NULL,
 PRIMARY KEY(owner_id,request_id)
) STRICT;
CREATE TRIGGER kept_messages_advances_change_cursor_on_insert AFTER INSERT ON kept_messages
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER kept_messages_advances_change_cursor_on_update AFTER UPDATE ON kept_messages
WHEN OLD.owner_id IS NOT NEW.owner_id OR OLD.request_id IS NOT NEW.request_id
 OR OLD.member_id IS NOT NEW.member_id OR OLD.at_ms IS NOT NEW.at_ms OR OLD.body IS NOT NEW.body
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER kept_messages_advances_change_cursor_on_delete AFTER DELETE ON kept_messages
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
