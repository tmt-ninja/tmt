-- A capture-only reply (#7126): a request typed to a driver that declares
-- `captures_replies` carries no reply command. Its capture binds by the exact
-- text that was typed (`prompt_text`), and its answer is recorded as the
-- request's own reply (`records_reply`). Both are fixed when the capture starts.
ALTER TABLE request_passthrough ADD COLUMN prompt_text TEXT
  CHECK (prompt_text IS NULL OR length(CAST(prompt_text AS BLOB)) >= 1);
ALTER TABLE request_passthrough ADD COLUMN records_reply INTEGER NOT NULL DEFAULT 0
  CHECK (records_reply IN (0,1) AND (records_reply = 0 OR prompt_text IS NOT NULL));
-- Why an answered capture's final could not be kept as the request's reply.
ALTER TABLE request_passthrough ADD COLUMN reply_refusal TEXT
  CHECK (reply_refusal IS NULL OR (records_reply = 1 AND reply_refusal IN ('too_large','closed','error')));
DROP TRIGGER request_passthrough_advances_change_cursor_on_update;
CREATE TRIGGER request_passthrough_advances_change_cursor_on_update AFTER UPDATE ON request_passthrough
WHEN OLD.request_id IS NOT NEW.request_id OR OLD.delivered_at_ms IS NOT NEW.delivered_at_ms OR OLD.state IS NOT NEW.state
  OR OLD.bound_session IS NOT NEW.bound_session OR OLD.bound_turn IS NOT NEW.bound_turn OR OLD.bound_at_ms IS NOT NEW.bound_at_ms
  OR OLD.answer_text IS NOT NEW.answer_text OR OLD.answer_truncated IS NOT NEW.answer_truncated
  OR OLD.answer_provider IS NOT NEW.answer_provider OR OLD.answer_ended_ms IS NOT NEW.answer_ended_ms
  OR OLD.settled_at_ms IS NOT NEW.settled_at_ms OR OLD.folded IS NOT NEW.folded OR OLD.answer_response IS NOT NEW.answer_response
  OR OLD.prompt_text IS NOT NEW.prompt_text OR OLD.records_reply IS NOT NEW.records_reply
  OR OLD.reply_refusal IS NOT NEW.reply_refusal
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
