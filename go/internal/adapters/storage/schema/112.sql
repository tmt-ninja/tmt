-- A check job runs an approved probe and an optional bounded evaluator run. Every
-- existing job is a message job and keeps its definition.
ALTER TABLE orchestration_jobs ADD COLUMN kind TEXT NOT NULL DEFAULT 'message'
 CHECK (kind IN ('message','check'));
ALTER TABLE orchestration_jobs ADD COLUMN check_definition TEXT
 CHECK ((kind='check') = (check_definition IS NOT NULL) AND
        (check_definition IS NULL OR (json_valid(check_definition) AND length(CAST(check_definition AS BLOB)) <= 262144)));

DROP TRIGGER orchestration_jobs_advances_change_cursor_on_update;
CREATE TRIGGER orchestration_jobs_advances_change_cursor_on_update AFTER UPDATE ON orchestration_jobs
WHEN OLD.id IS NOT NEW.id OR OLD.number IS NOT NEW.number OR OLD.revision IS NOT NEW.revision OR OLD.owner_id IS NOT NEW.owner_id OR OLD.room_id IS NOT NEW.room_id
 OR OLD.title IS NOT NEW.title OR OLD.message IS NOT NEW.message OR OLD.schedule IS NOT NEW.schedule
 OR OLD.priority IS NOT NEW.priority OR OLD.low_max_wait_ms IS NOT NEW.low_max_wait_ms
 OR OLD.kind IS NOT NEW.kind OR OLD.check_definition IS NOT NEW.check_definition
 OR OLD.pause_by IS NOT NEW.pause_by OR OLD.pause_ms IS NOT NEW.pause_ms
 OR OLD.pending_revision IS NOT NEW.pending_revision OR OLD.pending_ms IS NOT NEW.pending_ms OR OLD.removed IS NOT NEW.removed
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;

-- The recorded user's approval of one exact definition, with the PATH the
-- approving terminal had. A definition with another hash does not run.
CREATE TABLE orchestration_job_approvals (
 job_id TEXT PRIMARY KEY REFERENCES orchestration_jobs(id),
 definition_sha256 TEXT NOT NULL CHECK (length(definition_sha256)=64 AND definition_sha256 NOT GLOB '*[^0-9a-f]*'),
 probe_path TEXT NOT NULL CHECK (length(CAST(probe_path AS BLOB)) BETWEEN 1 AND 16384),
 approved_ms INTEGER NOT NULL CHECK (typeof(approved_ms)='integer' AND approved_ms BETWEEN 1 AND 9007199254740991)
);
CREATE TRIGGER orchestration_job_approvals_advances_change_cursor_on_insert AFTER INSERT ON orchestration_job_approvals
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER orchestration_job_approvals_advances_change_cursor_on_update AFTER UPDATE ON orchestration_job_approvals
WHEN OLD.job_id IS NOT NEW.job_id OR OLD.definition_sha256 IS NOT NEW.definition_sha256 OR OLD.probe_path IS NOT NEW.probe_path OR OLD.approved_ms IS NOT NEW.approved_ms
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER orchestration_job_approvals_advances_change_cursor_on_delete AFTER DELETE ON orchestration_job_approvals
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;

-- No row means daily limits of zero: no evaluator starts.
CREATE TABLE orchestration_check_budget (
 id INTEGER PRIMARY KEY CHECK (id=1),
 daily_runs INTEGER NOT NULL CHECK (typeof(daily_runs)='integer' AND daily_runs BETWEEN 0 AND 9007199254740991),
 daily_micro_usd INTEGER NOT NULL CHECK (typeof(daily_micro_usd)='integer' AND daily_micro_usd BETWEEN 0 AND 9007199254740991)
);
CREATE TRIGGER orchestration_check_budget_advances_change_cursor_on_insert AFTER INSERT ON orchestration_check_budget
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER orchestration_check_budget_advances_change_cursor_on_update AFTER UPDATE ON orchestration_check_budget
WHEN OLD.id IS NOT NEW.id OR OLD.daily_runs IS NOT NEW.daily_runs OR OLD.daily_micro_usd IS NOT NEW.daily_micro_usd
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER orchestration_check_budget_advances_change_cursor_on_delete AFTER DELETE ON orchestration_check_budget
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;

-- One history: a check run that sends nothing has no operation. outcome is NULL
-- for message runs. The cursor triggers are made after the copy, so the copy
-- does not advance the cursor.
CREATE TEMP TABLE orchestration_job_run_sequence_v112 AS SELECT seq FROM sqlite_sequence WHERE name='orchestration_job_runs';
CREATE TABLE orchestration_job_runs_v112 (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 job_id TEXT NOT NULL REFERENCES orchestration_jobs(id),
 revision INTEGER NOT NULL CHECK (revision BETWEEN 1 AND 9007199254740991),
 slot_ms INTEGER NOT NULL CHECK (typeof(slot_ms) = 'integer' AND slot_ms BETWEEN -9007199254740991 AND 9007199254740991),
 observed_slot_ms INTEGER NOT NULL CHECK (typeof(observed_slot_ms) = 'integer' AND observed_slot_ms BETWEEN -9007199254740991 AND 9007199254740991),
 manual INTEGER NOT NULL CHECK (manual IN (0,1)),
 operation_id TEXT UNIQUE REFERENCES office_dispatch_operations(operation_id),
 recorded_ms INTEGER NOT NULL CHECK (typeof(recorded_ms) = 'integer' AND recorded_ms BETWEEN 1 AND 9007199254740991),
 outcome TEXT CHECK (outcome IS NULL OR outcome IN ('running','ok','alert','error','skipped','missed')),
 finished_ms INTEGER CHECK (finished_ms IS NULL OR (typeof(finished_ms)='integer' AND finished_ms BETWEEN 1 AND 9007199254740991)),
 missed_through_ms INTEGER CHECK (missed_through_ms IS NULL OR (typeof(missed_through_ms)='integer' AND missed_through_ms BETWEEN slot_ms AND 9007199254740991)),
 result TEXT CHECK (result IS NULL OR (json_valid(result) AND length(CAST(result AS BLOB)) <= 131072)),
 error_code TEXT CHECK (error_code IS NULL OR length(CAST(error_code AS BLOB)) BETWEEN 1 AND 64),
 definition_sha256 TEXT CHECK (definition_sha256 IS NULL OR (length(definition_sha256)=64 AND definition_sha256 NOT GLOB '*[^0-9a-f]*')),
 evaluator TEXT CHECK (evaluator IS NULL OR length(CAST(evaluator AS BLOB)) BETWEEN 1 AND 32),
 model TEXT CHECK (model IS NULL OR length(CAST(model AS BLOB)) BETWEEN 1 AND 100),
 effort TEXT CHECK (effort IS NULL OR effort IN ('low','medium','high')),
 evaluator_started INTEGER CHECK (evaluator_started IS NULL OR evaluator_started IN (0,1)),
 evaluator_path TEXT CHECK (evaluator_path IS NULL OR length(CAST(evaluator_path AS BLOB)) BETWEEN 1 AND 4096),
 evaluator_version TEXT CHECK (evaluator_version IS NULL OR length(CAST(evaluator_version AS BLOB)) BETWEEN 1 AND 128),
 auth_method TEXT CHECK (auth_method IS NULL OR length(CAST(auth_method AS BLOB)) BETWEEN 1 AND 64),
 input_tokens INTEGER CHECK (input_tokens IS NULL OR (typeof(input_tokens)='integer' AND input_tokens BETWEEN 0 AND 9007199254740991)),
 output_tokens INTEGER CHECK (output_tokens IS NULL OR (typeof(output_tokens)='integer' AND output_tokens BETWEEN 0 AND 9007199254740991)),
 reserved_micro_usd INTEGER CHECK (reserved_micro_usd IS NULL OR (typeof(reserved_micro_usd)='integer' AND reserved_micro_usd BETWEEN 0 AND 9007199254740991)),
 cost_micro_usd INTEGER CHECK (cost_micro_usd IS NULL OR (typeof(cost_micro_usd)='integer' AND cost_micro_usd BETWEEN 0 AND 9007199254740991)),
 CHECK (outcome IS NOT NULL OR (operation_id IS NOT NULL AND finished_ms IS NULL AND result IS NULL
  AND definition_sha256 IS NULL AND evaluator IS NULL AND model IS NULL AND effort IS NULL AND evaluator_started IS NULL
  AND evaluator_path IS NULL AND evaluator_version IS NULL AND auth_method IS NULL AND input_tokens IS NULL AND output_tokens IS NULL AND reserved_micro_usd IS NULL AND cost_micro_usd IS NULL)),
 CHECK (outcome IS NOT 'running' OR (operation_id IS NULL AND finished_ms IS NULL AND result IS NULL)),
 CHECK ((outcome IS 'error') = (error_code IS NOT NULL)),
 CHECK ((outcome IS 'missed') = (missed_through_ms IS NOT NULL)),
 CHECK ((evaluator IS NULL) = (evaluator_started IS NULL)),
 CHECK (evaluator IS NOT NULL OR (model IS NULL AND effort IS NULL AND reserved_micro_usd IS NULL AND cost_micro_usd IS NULL))
);
INSERT INTO orchestration_job_runs_v112(id,job_id,revision,slot_ms,observed_slot_ms,manual,operation_id,recorded_ms)
 SELECT id,job_id,revision,slot_ms,observed_slot_ms,manual,operation_id,recorded_ms FROM orchestration_job_runs;
DROP TABLE orchestration_job_runs;
ALTER TABLE orchestration_job_runs_v112 RENAME TO orchestration_job_runs;
-- Copying surviving rows alone loses the high-water mark when newer runs were deleted.
UPDATE sqlite_sequence SET seq=MAX(seq,COALESCE((SELECT seq FROM orchestration_job_run_sequence_v112),seq))
 WHERE name='orchestration_job_runs';
INSERT INTO sqlite_sequence(name,seq)
 SELECT 'orchestration_job_runs',seq FROM orchestration_job_run_sequence_v112
 WHERE seq IS NOT NULL AND NOT EXISTS (SELECT 1 FROM sqlite_sequence WHERE name='orchestration_job_runs');
DROP TABLE orchestration_job_run_sequence_v112;
CREATE UNIQUE INDEX orchestration_job_runs_observed_slot ON orchestration_job_runs(job_id,observed_slot_ms) WHERE manual=0;
CREATE INDEX orchestration_job_runs_job ON orchestration_job_runs(job_id,id DESC);
CREATE TRIGGER orchestration_job_runs_advances_change_cursor_on_insert AFTER INSERT ON orchestration_job_runs
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER orchestration_job_runs_advances_change_cursor_on_update AFTER UPDATE ON orchestration_job_runs
WHEN OLD.id IS NOT NEW.id OR OLD.job_id IS NOT NEW.job_id OR OLD.revision IS NOT NEW.revision OR OLD.slot_ms IS NOT NEW.slot_ms OR OLD.observed_slot_ms IS NOT NEW.observed_slot_ms OR OLD.manual IS NOT NEW.manual OR OLD.operation_id IS NOT NEW.operation_id OR OLD.recorded_ms IS NOT NEW.recorded_ms
 OR OLD.outcome IS NOT NEW.outcome OR OLD.finished_ms IS NOT NEW.finished_ms OR OLD.missed_through_ms IS NOT NEW.missed_through_ms OR OLD.result IS NOT NEW.result OR OLD.error_code IS NOT NEW.error_code OR OLD.definition_sha256 IS NOT NEW.definition_sha256
 OR OLD.evaluator IS NOT NEW.evaluator OR OLD.model IS NOT NEW.model OR OLD.effort IS NOT NEW.effort OR OLD.evaluator_started IS NOT NEW.evaluator_started
 OR OLD.evaluator_path IS NOT NEW.evaluator_path OR OLD.evaluator_version IS NOT NEW.evaluator_version OR OLD.auth_method IS NOT NEW.auth_method OR OLD.input_tokens IS NOT NEW.input_tokens OR OLD.output_tokens IS NOT NEW.output_tokens OR OLD.reserved_micro_usd IS NOT NEW.reserved_micro_usd OR OLD.cost_micro_usd IS NOT NEW.cost_micro_usd
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
CREATE TRIGGER orchestration_job_runs_advances_change_cursor_on_delete AFTER DELETE ON orchestration_job_runs
BEGIN UPDATE change_cursor SET value=value+1 WHERE id=1; END;
