-- A limit is a number or the word 'unlimited'. The word is no number, so no reader
-- can take it for 0, which stops the evaluators. No row still means zero.
CREATE TABLE orchestration_check_budget_v114 (
 id INTEGER PRIMARY KEY CHECK (id=1),
 daily_runs INTEGER NOT NULL CHECK (daily_runs IS 'unlimited' OR (typeof(daily_runs)='integer' AND daily_runs BETWEEN 0 AND 9007199254740991)),
 daily_micro_usd INTEGER NOT NULL CHECK (daily_micro_usd IS 'unlimited' OR (typeof(daily_micro_usd)='integer' AND daily_micro_usd BETWEEN 0 AND 9007199254740991))
);
INSERT INTO orchestration_check_budget_v114(id,daily_runs,daily_micro_usd) SELECT id,daily_runs,daily_micro_usd FROM orchestration_check_budget;
DROP TABLE orchestration_check_budget;
ALTER TABLE orchestration_check_budget_v114 RENAME TO orchestration_check_budget;
CREATE TRIGGER orchestration_check_budget_advances_change_cursor_on_insert AFTER INSERT ON orchestration_check_budget
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER orchestration_check_budget_advances_change_cursor_on_update AFTER UPDATE ON orchestration_check_budget
WHEN OLD.id IS NOT NEW.id OR OLD.daily_runs IS NOT NEW.daily_runs OR OLD.daily_micro_usd IS NOT NEW.daily_micro_usd
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER orchestration_check_budget_advances_change_cursor_on_delete AFTER DELETE ON orchestration_check_budget
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;

-- A row means that the user switched the approval of all checks off. No row means
-- that every check needs its own approval. probe_path is the PATH of the terminal
-- that switched it off; a check without a valid approval runs with it.
CREATE TABLE orchestration_check_approval_off (
 id INTEGER PRIMARY KEY CHECK (id=1),
 probe_path TEXT NOT NULL CHECK (length(CAST(probe_path AS BLOB)) BETWEEN 1 AND 16384),
 off_ms INTEGER NOT NULL CHECK (typeof(off_ms)='integer' AND off_ms BETWEEN 1 AND 9007199254740991)
);
CREATE TRIGGER orchestration_check_approval_off_advances_change_cursor_on_insert AFTER INSERT ON orchestration_check_approval_off
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER orchestration_check_approval_off_advances_change_cursor_on_update AFTER UPDATE ON orchestration_check_approval_off
WHEN OLD.id IS NOT NEW.id OR OLD.probe_path IS NOT NEW.probe_path OR OLD.off_ms IS NOT NEW.off_ms
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER orchestration_check_approval_off_advances_change_cursor_on_delete AFTER DELETE ON orchestration_check_approval_off
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;

-- 1 marks a check that ran while it had no valid approval of its own.
ALTER TABLE orchestration_job_runs ADD COLUMN without_approval INTEGER NOT NULL DEFAULT 0
 CHECK (without_approval IN (0,1) AND (without_approval=0 OR definition_sha256 IS NOT NULL));
DROP TRIGGER orchestration_job_runs_advances_change_cursor_on_update;
CREATE TRIGGER orchestration_job_runs_advances_change_cursor_on_update AFTER UPDATE ON orchestration_job_runs
WHEN OLD.id IS NOT NEW.id OR OLD.job_id IS NOT NEW.job_id OR OLD.revision IS NOT NEW.revision OR OLD.slot_ms IS NOT NEW.slot_ms OR OLD.observed_slot_ms IS NOT NEW.observed_slot_ms OR OLD.manual IS NOT NEW.manual OR OLD.operation_id IS NOT NEW.operation_id OR OLD.recorded_ms IS NOT NEW.recorded_ms
 OR OLD.outcome IS NOT NEW.outcome OR OLD.finished_ms IS NOT NEW.finished_ms OR OLD.missed_through_ms IS NOT NEW.missed_through_ms OR OLD.result IS NOT NEW.result OR OLD.error_code IS NOT NEW.error_code OR OLD.definition_sha256 IS NOT NEW.definition_sha256
 OR OLD.evaluator IS NOT NEW.evaluator OR OLD.model IS NOT NEW.model OR OLD.effort IS NOT NEW.effort OR OLD.evaluator_started IS NOT NEW.evaluator_started
 OR OLD.evaluator_path IS NOT NEW.evaluator_path OR OLD.evaluator_version IS NOT NEW.evaluator_version OR OLD.auth_method IS NOT NEW.auth_method OR OLD.input_tokens IS NOT NEW.input_tokens OR OLD.output_tokens IS NOT NEW.output_tokens OR OLD.reserved_micro_usd IS NOT NEW.reserved_micro_usd OR OLD.cost_micro_usd IS NOT NEW.cost_micro_usd
 OR OLD.without_approval IS NOT NEW.without_approval
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
