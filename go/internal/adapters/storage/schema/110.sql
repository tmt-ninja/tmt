-- Index wake-up turn requests by start time (#8614): `digest.wakeTurns` and
-- `digest_rhythm` look up a turn's `request_turns` rows by `started_ms` instead
-- of scanning every `request_attempts` row for the recipient.
CREATE INDEX request_turns_by_start ON request_turns(started_ms, request_id);
