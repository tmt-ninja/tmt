-- Older messages have no independent attribution. Never infer one from text.
ALTER TABLE request_delivery_policies ADD COLUMN remote_device TEXT
  CHECK (remote_device IS NULL OR length(CAST(remote_device AS BLOB)) BETWEEN 1 AND 64);

DROP TRIGGER request_delivery_policies_advances_change_cursor_on_update;
CREATE TRIGGER request_delivery_policies_advances_change_cursor_on_update AFTER UPDATE ON request_delivery_policies
WHEN OLD.request_id IS NOT NEW.request_id
  OR OLD.urgent IS NOT NEW.urgent
  OR OLD.kind IS NOT NEW.kind
  OR OLD.automatic IS NOT NEW.automatic
  OR OLD.mode IS NOT NEW.mode
  OR OLD.remote_device IS NOT NEW.remote_device
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
