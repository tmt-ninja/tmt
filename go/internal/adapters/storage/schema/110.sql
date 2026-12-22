-- Index request_turns by started_ms so digest.wakeTurns resolves each turn's
-- handed-over requests without scanning every request_attempts row for the recipient.
CREATE INDEX request_turns_by_started ON request_turns(started_ms, request_id);
