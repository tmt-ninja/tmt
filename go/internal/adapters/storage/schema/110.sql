-- `digest.wakeTurns` finds each wake-up turn's requests by the turn's start. Without this the
-- read walks every retained request of the recipient once per turn (#8614).
CREATE INDEX request_turns_by_start ON request_turns(started_ms);
