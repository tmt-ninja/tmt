-- NULL also covers a clock lost between starting a program and recording it.
ALTER TABLE orchestration_job_runs ADD COLUMN process_group INTEGER
 CHECK (process_group IS NULL OR (typeof(process_group)='integer' AND process_group BETWEEN 2 AND 2147483647));

DROP TRIGGER orchestration_job_runs_advances_change_cursor_on_update;
CREATE TRIGGER orchestration_job_runs_advances_change_cursor_on_update AFTER UPDATE ON orchestration_job_runs
WHEN OLD.id IS NOT NEW.id OR OLD.job_id IS NOT NEW.job_id OR OLD.revision IS NOT NEW.revision OR OLD.slot_ms IS NOT NEW.slot_ms OR OLD.observed_slot_ms IS NOT NEW.observed_slot_ms OR OLD.manual IS NOT NEW.manual OR OLD.operation_id IS NOT NEW.operation_id OR OLD.recorded_ms IS NOT NEW.recorded_ms
 OR OLD.outcome IS NOT NEW.outcome OR OLD.finished_ms IS NOT NEW.finished_ms OR OLD.missed_through_ms IS NOT NEW.missed_through_ms OR OLD.result IS NOT NEW.result OR OLD.error_code IS NOT NEW.error_code OR OLD.definition_sha256 IS NOT NEW.definition_sha256
 OR OLD.evaluator IS NOT NEW.evaluator OR OLD.model IS NOT NEW.model OR OLD.effort IS NOT NEW.effort OR OLD.evaluator_started IS NOT NEW.evaluator_started
 OR OLD.evaluator_path IS NOT NEW.evaluator_path OR OLD.evaluator_version IS NOT NEW.evaluator_version OR OLD.auth_method IS NOT NEW.auth_method OR OLD.input_tokens IS NOT NEW.input_tokens OR OLD.output_tokens IS NOT NEW.output_tokens OR OLD.reserved_micro_usd IS NOT NEW.reserved_micro_usd OR OLD.cost_micro_usd IS NOT NEW.cost_micro_usd
 OR OLD.without_approval IS NOT NEW.without_approval OR OLD.process_group IS NOT NEW.process_group
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
