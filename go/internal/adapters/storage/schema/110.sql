-- Two reads name a wake turn's requests by the start of the turn (`request_turns.started_ms`):
-- `digest.wakeTurns` and `digest.rhythm`. Without this index each turn walked every request its
-- recipient holds (#8614). `request_id` makes the index covering: with `started_ms` alone the
-- rhythm read still starts from the recipient.
CREATE INDEX request_turns_by_start ON request_turns(started_ms, request_id);
