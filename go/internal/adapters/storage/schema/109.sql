ALTER TABLE orchestration_jobs ADD COLUMN priority TEXT NOT NULL DEFAULT 'normal'
 CHECK (priority IN ('urgent','normal','low'));
ALTER TABLE orchestration_jobs ADD COLUMN low_max_wait_ms INTEGER
 CHECK (low_max_wait_ms IS NULL OR
        (priority='low' AND typeof(low_max_wait_ms)='integer' AND low_max_wait_ms BETWEEN 30000 AND 3600000));

DROP TRIGGER orchestration_jobs_advances_change_cursor_on_update;
CREATE TRIGGER orchestration_jobs_advances_change_cursor_on_update AFTER UPDATE ON orchestration_jobs
WHEN OLD.id IS NOT NEW.id OR OLD.number IS NOT NEW.number OR OLD.revision IS NOT NEW.revision OR OLD.owner_id IS NOT NEW.owner_id OR OLD.room_id IS NOT NEW.room_id
 OR OLD.title IS NOT NEW.title OR OLD.message IS NOT NEW.message OR OLD.schedule IS NOT NEW.schedule
 OR OLD.priority IS NOT NEW.priority OR OLD.low_max_wait_ms IS NOT NEW.low_max_wait_ms
 OR OLD.pause_by IS NOT NEW.pause_by OR OLD.pause_ms IS NOT NEW.pause_ms
 OR OLD.pending_revision IS NOT NEW.pending_revision OR OLD.pending_ms IS NOT NEW.pending_ms OR OLD.removed IS NOT NEW.removed
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
