-- The latest scheduled start of a message job that failed before Core accepted
-- its message. It is not a run: the slot stays free. current is 0 once a later
-- run of the job was accepted.
CREATE TABLE orchestration_job_failures (
 job_id TEXT PRIMARY KEY REFERENCES orchestration_jobs(id),
 slot_ms INTEGER NOT NULL CHECK (typeof(slot_ms)='integer' AND slot_ms BETWEEN -9007199254740991 AND 9007199254740991),
 recorded_ms INTEGER NOT NULL CHECK (typeof(recorded_ms)='integer' AND recorded_ms BETWEEN 1 AND 9007199254740991),
 code TEXT NOT NULL CHECK (length(code) BETWEEN 1 AND 64 AND code NOT GLOB '*[^A-Z0-9_]*'),
 message TEXT NOT NULL CHECK (length(CAST(message AS BLOB)) <= 1024),
 current INTEGER NOT NULL DEFAULT 1 CHECK (current IN (0,1))
);
CREATE TRIGGER orchestration_job_failures_advances_change_cursor_on_insert AFTER INSERT ON orchestration_job_failures
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER orchestration_job_failures_advances_change_cursor_on_update AFTER UPDATE ON orchestration_job_failures
WHEN OLD.job_id IS NOT NEW.job_id OR OLD.slot_ms IS NOT NEW.slot_ms OR OLD.recorded_ms IS NOT NEW.recorded_ms OR OLD.code IS NOT NEW.code OR OLD.message IS NOT NEW.message OR OLD.current IS NOT NEW.current
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER orchestration_job_failures_advances_change_cursor_on_delete AFTER DELETE ON orchestration_job_failures
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
