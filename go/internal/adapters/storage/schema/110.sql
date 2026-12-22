-- A wake turn names its requests by the start of the turn (`digest.wakeTurns`, `request_turns.started_ms`).
-- Without this index each returned turn walked every request its recipient holds (#8614).
CREATE INDEX request_turns_by_start ON request_turns(started_ms, request_id);
