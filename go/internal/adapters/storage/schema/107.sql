-- Start at rollout. Older batches do not establish a message count.
ALTER TABLE digest_counters ADD COLUMN settled_messages INTEGER NOT NULL DEFAULT 0
 CHECK (settled_messages BETWEEN 0 AND 9007199254740991);
ALTER TABLE focus_checklists ADD COLUMN discipline TEXT;

DROP TRIGGER digest_counters_advances_change_cursor_on_update;
CREATE TRIGGER digest_counters_advances_change_cursor_on_update AFTER UPDATE ON digest_counters
WHEN OLD.settled_messages IS NOT NEW.settled_messages
  OR OLD.identity_id IS NOT NEW.identity_id
  OR OLD.due_through_sequence IS NOT NEW.due_through_sequence
  OR OLD.delivered_digests IS NOT NEW.delivered_digests
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
DROP TRIGGER focus_checklists_advances_change_cursor_on_update;
CREATE TRIGGER focus_checklists_advances_change_cursor_on_update AFTER UPDATE ON focus_checklists
WHEN OLD.discipline IS NOT NEW.discipline
  OR OLD.id IS NOT NEW.id
  OR OLD.identity_id IS NOT NEW.identity_id
  OR OLD.attempt_token IS NOT NEW.attempt_token
  OR OLD.through_sequence IS NOT NEW.through_sequence
  OR OLD.state IS NOT NEW.state
  OR OLD.created_at_ms IS NOT NEW.created_at_ms
  OR OLD.opportunity IS NOT NEW.opportunity
  OR OLD.sealed_count IS NOT NEW.sealed_count
  OR OLD.settled_at_ms IS NOT NEW.settled_at_ms
  OR OLD.settlement_sequence IS NOT NEW.settlement_sequence
  OR OLD.confirmed_at_ms IS NOT NEW.confirmed_at_ms
  OR OLD.orchestration_context IS NOT NEW.orchestration_context
  OR OLD.projection IS NOT NEW.projection
  OR OLD.summary_urgent_count IS NOT NEW.summary_urgent_count
BEGIN UPDATE change_cursor SET value = value + 1 WHERE id = 1; END;
