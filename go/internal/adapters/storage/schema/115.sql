-- When a user or agent last changed the job. After a gap without a clock, a time
-- before it is not a missed one. Null means that the job is older than this column.
ALTER TABLE orchestration_jobs ADD COLUMN changed_ms INTEGER
 CHECK (changed_ms IS NULL OR (typeof(changed_ms)='integer' AND changed_ms BETWEEN 1 AND 9007199254740991));
