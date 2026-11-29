-- A quiet final is a confirmation whose originator notice never wakes the sender:
-- Digest holds it for the next batch something else opens (#6985). A sparse
-- marker beside the final, removed with it.
CREATE TABLE quiet_responses (
  request_id TEXT PRIMARY KEY NOT NULL
    REFERENCES request_responses(request_id) ON DELETE CASCADE
);
CREATE TRIGGER quiet_responses_advances_change_cursor_on_insert AFTER INSERT ON quiet_responses
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER quiet_responses_advances_change_cursor_on_update AFTER UPDATE ON quiet_responses
WHEN OLD.request_id IS NOT NEW.request_id
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER quiet_responses_advances_change_cursor_on_delete AFTER DELETE ON quiet_responses
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
