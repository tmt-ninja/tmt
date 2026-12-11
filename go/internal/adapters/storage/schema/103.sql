-- A line an agent asked to type into another member's extra terminal (#7184). The ask is an
-- ordinary request from the agent to the configured person; this row holds what Allow types
-- and where. It rides the request through the cascade. `pending` until the person answers
-- or `expires_at_ms` passes; the request's own final then tells the agent the outcome.
CREATE TABLE terminal_sends (
 request_id TEXT PRIMARY KEY REFERENCES request_attempts(request_id) ON DELETE CASCADE,
 terminal_id TEXT NOT NULL CHECK (length(terminal_id) = 37 AND substr(terminal_id, 1, 5) = 'term_'),
 member_identity_id TEXT NOT NULL CHECK (length(member_identity_id) = 36),
 sender_identity_id TEXT NOT NULL CHECK (length(sender_identity_id) = 36),
 line TEXT NOT NULL CHECK (length(CAST(line AS BLOB)) BETWEEN 1 AND 4096),
 created_at_ms INTEGER NOT NULL CHECK (typeof(created_at_ms) = 'integer' AND created_at_ms BETWEEN 1 AND 9007199254740991),
 expires_at_ms INTEGER NOT NULL CHECK (typeof(expires_at_ms) = 'integer' AND expires_at_ms > created_at_ms AND expires_at_ms <= 9007199254740991),
 state TEXT NOT NULL CHECK (state IN ('pending','allowed','typed','denied','expired','failed')),
 settled_at_ms INTEGER CHECK (settled_at_ms IS NULL OR (typeof(settled_at_ms) = 'integer' AND settled_at_ms BETWEEN 1 AND 9007199254740991)),
 failure TEXT CHECK (failure IS NULL OR length(failure) BETWEEN 1 AND 64),
 -- Where the person answered (a device or board label the client gave), for the settled card.
 answered_via TEXT CHECK (answered_via IS NULL OR length(CAST(answered_via AS BLOB)) BETWEEN 1 AND 64),
 CHECK ((state IN ('pending','allowed')) = (settled_at_ms IS NULL)),
 CHECK ((state = 'failed') = (failure IS NOT NULL))
);
CREATE INDEX terminal_sends_open ON terminal_sends(terminal_id, state) WHERE state IN ('pending','allowed');
CREATE INDEX terminal_sends_sender ON terminal_sends(sender_identity_id, terminal_id, created_at_ms);
CREATE TRIGGER terminal_sends_advances_change_cursor_on_insert AFTER INSERT ON terminal_sends
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER terminal_sends_advances_change_cursor_on_update AFTER UPDATE ON terminal_sends
WHEN OLD.request_id IS NOT NEW.request_id OR OLD.terminal_id IS NOT NEW.terminal_id
  OR OLD.member_identity_id IS NOT NEW.member_identity_id OR OLD.sender_identity_id IS NOT NEW.sender_identity_id
  OR OLD.line IS NOT NEW.line OR OLD.created_at_ms IS NOT NEW.created_at_ms OR OLD.expires_at_ms IS NOT NEW.expires_at_ms
  OR OLD.state IS NOT NEW.state OR OLD.settled_at_ms IS NOT NEW.settled_at_ms OR OLD.failure IS NOT NEW.failure
  OR OLD.answered_via IS NOT NEW.answered_via
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
CREATE TRIGGER terminal_sends_advances_change_cursor_on_delete AFTER DELETE ON terminal_sends
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
